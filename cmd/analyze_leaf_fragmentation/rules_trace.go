// このファイルの rule の読み込みと trace の走査は cmd/analyze_lpm_prefix_coverage から写したもの。
// 違いは matcher が読み込んだ rule の一覧（rules）を持つことだけ。
package main

import (
	"bufio"
	"encoding/binary"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
	"github.com/google/gopacket/pcapgo"
)

const bins = 33

type prefixKey struct {
	network uint32
	length  uint8
}

type matcher struct {
	by24        []uint8
	longer      [bins]map[uint32]struct{}
	longLengths []int
	ribCounts   [bins]uint64
	rules       []prefixKey
}

type packetReader interface {
	ZeroCopyReadPacketData() ([]byte, gopacket.CaptureInfo, error)
	LinkType() layers.LinkType
}

type scanStats struct {
	totalPackets     uint64
	validPackets     uint64
	nonIPv4Packets   uint64
	nonTCPUDPPackets uint64
	parseErrors      uint64
}

func prefixMask(length int) uint32 {
	if length == 0 {
		return 0
	}
	return ^uint32(0) << (32 - length)
}

func (m *matcher) match(ip uint32) prefixKey {
	for _, length := range m.longLengths {
		network := ip & prefixMask(length)
		if _, ok := m.longer[length][network]; ok {
			return prefixKey{network: network, length: uint8(length)}
		}
	}
	length := int(m.by24[ip>>8])
	return prefixKey{network: ip & prefixMask(length), length: uint8(length)}
}

func loadRules(path string) (*matcher, int, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer file.Close()
	m := &matcher{by24: make([]uint8, 1<<24)}
	var short [25][]uint32
	seen := make(map[prefixKey]struct{})
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	lineNumber := 0
	for scanner.Scan() {
		lineNumber++
		line := strings.TrimSpace(strings.SplitN(scanner.Text(), "#", 2)[0])
		if line == "" {
			continue
		}
		network, length, err := parseRulePrefix(strings.Fields(line))
		if err != nil {
			return nil, 0, fmt.Errorf("line %d: %w", lineNumber, err)
		}
		key := prefixKey{network: network, length: uint8(length)}
		if _, duplicate := seen[key]; duplicate {
			continue
		}
		seen[key] = struct{}{}
		m.rules = append(m.rules, key)
		m.ribCounts[length]++
		if length <= 24 {
			short[length] = append(short[length], network)
		} else {
			if m.longer[length] == nil {
				m.longer[length] = make(map[uint32]struct{})
			}
			m.longer[length][network] = struct{}{}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, 0, err
	}
	for length := 0; length <= 24; length++ {
		span := 1 << (24 - length)
		for _, network := range short[length] {
			start := int(network >> 8)
			for offset := 0; offset < span; offset++ {
				m.by24[start+offset] = uint8(length)
			}
		}
	}
	for length := 32; length >= 25; length-- {
		if len(m.longer[length]) != 0 {
			m.longLengths = append(m.longLengths, length)
		}
	}
	return m, len(seen), nil
}

func parseRulePrefix(fields []string) (uint32, int, error) {
	if len(fields) == 0 {
		return 0, 0, errors.New("empty rule")
	}
	address := fields[0]
	length := -1
	if strings.Contains(address, "/") {
		ip, network, err := net.ParseCIDR(address)
		if err != nil || ip.To4() == nil {
			return 0, 0, fmt.Errorf("invalid IPv4 CIDR %q", address)
		}
		length, _ = network.Mask.Size()
		address = ip.String()
	} else {
		if len(fields) < 2 {
			return 0, 0, errors.New("expected '<ip> <prefix-length>'")
		}
		var err error
		length, err = strconv.Atoi(fields[1])
		if err != nil {
			return 0, 0, fmt.Errorf("invalid prefix length %q", fields[1])
		}
	}
	if length < 0 || length > 32 {
		return 0, 0, fmt.Errorf("prefix length out of range: %d", length)
	}
	ip := net.ParseIP(address).To4()
	if ip == nil {
		return 0, 0, fmt.Errorf("invalid IPv4 address %q", address)
	}
	return binary.BigEndian.Uint32(ip) & prefixMask(length), length, nil
}

func scanTrace(path string, maxPackets, progressInterval uint64, visit func(uint32)) (scanStats, error) {
	if isTextTrace(path) {
		return scanTextTrace(path, maxPackets, progressInterval, visit)
	}
	reader, closer, err := openCapture(path)
	if err != nil {
		return scanStats{}, err
	}
	defer closer.Close()
	stats := scanStats{}
	decodeOptions := gopacket.DecodeOptions{Lazy: false, NoCopy: true}
	for {
		data, _, err := reader.ZeroCopyReadPacketData()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return stats, err
		}
		stats.totalPackets++
		packet := gopacket.NewPacket(data, reader.LinkType(), decodeOptions)
		if packet.ErrorLayer() != nil {
			stats.parseErrors++
		}
		ipLayer := packet.Layer(layers.LayerTypeIPv4)
		if ipLayer == nil {
			stats.nonIPv4Packets++
			continue
		}
		ipv4, ok := ipLayer.(*layers.IPv4)
		if !ok || ipv4.DstIP.To4() == nil {
			stats.parseErrors++
			continue
		}
		if ipv4.Protocol != layers.IPProtocolTCP && ipv4.Protocol != layers.IPProtocolUDP {
			stats.nonTCPUDPPackets++
			continue
		}
		stats.validPackets++
		visit(binary.BigEndian.Uint32(ipv4.DstIP.To4()))
		if progressInterval > 0 && stats.validPackets%progressInterval == 0 {
			fmt.Fprintf(os.Stderr, "%s: processed %d valid packets\n", filepath.Base(path), stats.validPackets)
		}
		if maxPackets > 0 && stats.validPackets >= maxPackets {
			break
		}
	}
	return stats, nil
}

func scanTextTrace(path string, maxPackets, progressInterval uint64, visit func(uint32)) (scanStats, error) {
	file, err := os.Open(path)
	if err != nil {
		return scanStats{}, err
	}
	defer file.Close()
	stats := scanStats{}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		stats.totalPackets++
		record, err := splitTraceLine(line)
		if err != nil || len(record) < 4 {
			stats.parseErrors++
			continue
		}
		var dstText, proto string
		if len(record) == 7 {
			dstText, proto = record[3], strings.ToLower(record[4])
		} else if len(record) >= 8 {
			dstText, proto = record[3], strings.ToLower(record[5])
		} else {
			stats.parseErrors++
			continue
		}
		if proto != "tcp" && proto != "udp" && proto != "6" && proto != "17" {
			stats.nonTCPUDPPackets++
			continue
		}
		dst := net.ParseIP(dstText).To4()
		if dst == nil {
			stats.parseErrors++
			continue
		}
		stats.validPackets++
		visit(binary.BigEndian.Uint32(dst))
		if progressInterval > 0 && stats.validPackets%progressInterval == 0 {
			fmt.Fprintf(os.Stderr, "%s: processed %d valid packets\n", filepath.Base(path), stats.validPackets)
		}
		if maxPackets > 0 && stats.validPackets >= maxPackets {
			break
		}
	}
	return stats, scanner.Err()
}

func splitTraceLine(line string) ([]string, error) {
	if strings.Contains(line, ",") {
		reader := csv.NewReader(strings.NewReader(line))
		reader.FieldsPerRecord = -1
		return reader.Read()
	}
	return strings.Fields(line), nil
}

func isTextTrace(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".txt", ".csv", ".tsv", ".p7", ".data":
		return true
	default:
		return false
	}
}

func openCapture(path string) (packetReader, io.Closer, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	if strings.EqualFold(filepath.Ext(path), ".pcapng") {
		reader, err := pcapgo.NewNgReader(file, pcapgo.DefaultNgReaderOptions)
		if err != nil {
			file.Close()
			return nil, nil, err
		}
		return reader, file, nil
	}
	reader, err := pcapgo.NewReader(file)
	if err != nil {
		file.Close()
		return nil, nil, err
	}
	return reader, file, nil
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "error: "+format+"\n", args...)
	os.Exit(1)
}
