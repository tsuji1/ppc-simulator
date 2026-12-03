// analyze_leaf_fragmentation は、VPC（exclusive）が rule をどれだけ細かい entry に分けて入れているかを数える。
//
// VPC はパケットの宛先の leaf 長（/i のブロックの中にそれより長い rule が無くなる最小の i、
// シミュレータの IsLeafIndex と同じ）の長さで entry を入れる。中に長い rule を持つ rule（例: /24 を持つ /16）は、
// 長い rule を除いた残りが「中に rule を持たない最大のブロック」（leaf ブロック）に分かれ、ブロックごとに別の entry になる。
// leaf 長が格納範囲（既定 /1〜/24）より長い宛先は exclusive では入らない。
//
// 出力（-output-dir）:
//
//	rule_pieces_by_length.csv  rule 表だけから: rule の長さごとに、分かれる rule の数と leaf ブロック数
//	rule_pieces_hist.csv       rule 表だけから: 1 rule が分かれる leaf ブロック数（格納範囲内）の分布
//	trace_by_owner_length.csv  trace から: パケットが当たる rule の長さごとに、触れた rule 数・leaf ブロック数・入らないパケット数
//	trace_pieces_hist.csv      trace から: 触れた rule 1 つあたり、触れた leaf ブロック数の分布（rule 数とパケット数）
//	trace_summary.csv          trace 全体の要約
//
// 「leaf ブロックの持ち主（owner）」は、そのブロックの LPM の rule（ブロックを覆う最も長い rule）。
package main

import (
	"encoding/csv"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
)

type options struct {
	ruleFile         string
	traceFile        string
	label            string
	outputDir        string
	maxPackets       uint64
	minLen           int
	maxLen           int
	progressInterval uint64
}

// tree は、中に自分より長い rule を持つブロック（内部ノード）の集合を長さごとに持つ。
type tree struct {
	internal [bins]map[uint32]struct{}
}

func buildTree(rules []prefixKey) *tree {
	t := &tree{}
	for i := range t.internal {
		t.internal[i] = make(map[uint32]struct{})
	}
	for _, r := range rules {
		for i := 0; i < int(r.length); i++ {
			t.internal[i][r.network&prefixMask(i)] = struct{}{}
		}
	}
	return t
}

// leafLen は IsLeafIndex と同じ値（/i のブロックの中に長さ > i の rule が無い最小の i）を返す。
func (t *tree) leafLen(ip uint32) int {
	for i := 0; i < bins; i++ {
		if _, ok := t.internal[i][ip&prefixMask(i)]; !ok {
			return i
		}
	}
	return 32
}

type ownerPieces struct {
	cacheable   uint64 // 長さが格納範囲内の leaf ブロック数
	uncacheable uint64 // 格納範囲より長い leaf ブロック数（exclusive では入らない）
}

// staticPieces は rule 表の leaf ブロックをすべて列挙し、owner の rule ごとに数える。
func staticPieces(t *tree, m *matcher, maxLen int) map[prefixKey]*ownerPieces {
	result := make(map[prefixKey]*ownerPieces)
	add := func(network uint32, length int) {
		owner := m.match(network)
		p := result[owner]
		if p == nil {
			p = &ownerPieces{}
			result[owner] = p
		}
		if length <= maxLen {
			p.cacheable++
		} else {
			p.uncacheable++
		}
	}
	if len(t.internal[0]) == 0 {
		add(0, 0)
		return result
	}
	for i := 0; i < 32; i++ {
		for network := range t.internal[i] {
			for bit := uint32(0); bit < 2; bit++ {
				child := network | bit<<(31-i)
				if _, ok := t.internal[i+1][child]; !ok {
					add(child, i+1)
				}
			}
		}
	}
	return result
}

type traceResult struct {
	packets          uint64
	rejectedPackets  uint64
	blockPackets     map[prefixKey]uint64 // 格納される leaf ブロック → パケット数
	rejectedByOwner  map[prefixKey]uint64 // 入らないパケットの owner → パケット数
	ownerPacketCount map[prefixKey]uint64 // 格納されるパケットの owner → パケット数
}

func main() {
	opts, err := parseOptions()
	if err != nil {
		fatalf("%v", err)
	}
	if err := os.MkdirAll(opts.outputDir, 0o755); err != nil {
		fatalf("create output directory: %v", err)
	}
	m, ruleCount, err := loadRules(opts.ruleFile)
	if err != nil {
		fatalf("load rules: %v", err)
	}
	t := buildTree(m.rules)
	pieces := staticPieces(t, m, opts.maxLen)
	if err := writeStatic(opts, m, t, pieces); err != nil {
		fatalf("write static: %v", err)
	}
	fmt.Printf("rules: %d, owners with leaf blocks: %d\n", ruleCount, len(pieces))

	if opts.traceFile == "" {
		return
	}
	res := traceResult{
		blockPackets:     make(map[prefixKey]uint64),
		rejectedByOwner:  make(map[prefixKey]uint64),
		ownerPacketCount: make(map[prefixKey]uint64),
	}
	stats, err := scanTrace(opts.traceFile, opts.maxPackets, opts.progressInterval, func(dst uint32) {
		res.packets++
		leaf := t.leafLen(dst)
		owner := m.match(dst)
		if leaf > opts.maxLen {
			res.rejectedPackets++
			res.rejectedByOwner[owner]++
			return
		}
		length := leaf
		if length < opts.minLen {
			length = opts.minLen
		}
		res.blockPackets[prefixKey{network: dst & prefixMask(length), length: uint8(length)}]++
		res.ownerPacketCount[owner]++
	})
	if err != nil {
		fatalf("scan trace: %v", err)
	}
	if stats.validPackets == 0 {
		fatalf("trace has no valid IPv4 TCP/UDP packets")
	}
	if err := writeTrace(opts, m, t, pieces, &res); err != nil {
		fatalf("write trace: %v", err)
	}
	fmt.Printf("label: %s, packets: %d, rejected: %d, distinct leaf blocks: %d, distinct owners: %d\n",
		opts.label, res.packets, res.rejectedPackets, len(res.blockPackets), len(res.ownerPacketCount))
}

func parseOptions() (options, error) {
	var opts options
	flag.StringVar(&opts.ruleFile, "rulefile", "", "routing rule file")
	flag.StringVar(&opts.traceFile, "trace", "", "pcap, pcapng, or simulator text trace（省略すると rule 表の集計だけ）")
	flag.StringVar(&opts.label, "label", "", "condition label written to CSV")
	flag.StringVar(&opts.outputDir, "output-dir", "", "output directory")
	flag.Uint64Var(&opts.maxPackets, "max", 10_000_000, "maximum valid IPv4 TCP/UDP packets; 0 reads all")
	flag.IntVar(&opts.minLen, "min-len", 1, "格納範囲の最短の長さ（leaf がこれより短いときはこの長さで入れる）")
	flag.IntVar(&opts.maxLen, "max-len", 24, "格納範囲の最長の長さ（leaf がこれより長い宛先は入らない）")
	flag.Uint64Var(&opts.progressInterval, "progress-interval", 1_000_000, "progress interval in valid packets; 0 disables")
	flag.Parse()
	if opts.ruleFile == "" || opts.outputDir == "" {
		return opts, errors.New("--rulefile and --output-dir are required")
	}
	if opts.label == "" {
		opts.label = filepath.Base(opts.traceFile)
	}
	if opts.minLen < 0 || opts.maxLen > 32 || opts.minLen > opts.maxLen {
		return opts, errors.New("invalid --min-len/--max-len")
	}
	return opts, nil
}

func isFragmented(t *tree, r prefixKey) bool {
	_, ok := t.internal[r.length][r.network]
	return ok
}

func u(v uint64) string  { return strconv.FormatUint(v, 10) }
func f(v float64) string { return strconv.FormatFloat(v, 'g', 6, 64) }

func ratio(a, b uint64) float64 {
	if b == 0 {
		return 0
	}
	return float64(a) / float64(b)
}

func writeCSV(path string, header []string, rows [][]string) error {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	w := csv.NewWriter(file)
	if err := w.Write(header); err != nil {
		return err
	}
	if err := w.WriteAll(rows); err != nil {
		return err
	}
	return w.Error()
}

func writeStatic(opts options, m *matcher, t *tree, pieces map[prefixKey]*ownerPieces) error {
	type agg struct {
		rules, fragmented, withUncacheable, cacheable, uncacheable, maxCacheable uint64
	}
	var byLen [bins]agg
	hist := map[[2]uint64]uint64{} // (rule の長さ, 格納範囲内の leaf ブロック数) → rule 数
	for _, r := range m.rules {
		a := &byLen[r.length]
		a.rules++
		p := pieces[r]
		var c, g uint64
		if p != nil {
			c, g = p.cacheable, p.uncacheable
		}
		if isFragmented(t, r) {
			a.fragmented++
		}
		if g > 0 {
			a.withUncacheable++
		}
		a.cacheable += c
		a.uncacheable += g
		if c > a.maxCacheable {
			a.maxCacheable = c
		}
		hist[[2]uint64{uint64(r.length), c}]++
	}
	rows := [][]string{}
	for l := 0; l < bins; l++ {
		a := byLen[l]
		if a.rules == 0 {
			continue
		}
		rows = append(rows, []string{opts.label, strconv.Itoa(l), u(a.rules), u(a.fragmented), u(a.withUncacheable),
			u(a.cacheable), u(a.uncacheable), f(ratio(a.cacheable, a.rules)), u(a.maxCacheable)})
	}
	if err := writeCSV(filepath.Join(opts.outputDir, "rule_pieces_by_length.csv"),
		[]string{"condition", "rule_length", "rules", "fragmented_rules", "rules_with_uncacheable_blocks",
			"cacheable_leaf_blocks", "uncacheable_leaf_blocks", "cacheable_blocks_per_rule", "max_cacheable_blocks"}, rows); err != nil {
		return err
	}
	keys := make([][2]uint64, 0, len(hist))
	for k := range hist {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i][0] != keys[j][0] {
			return keys[i][0] < keys[j][0]
		}
		return keys[i][1] < keys[j][1]
	})
	rows = rows[:0]
	for _, k := range keys {
		rows = append(rows, []string{opts.label, u(k[0]), u(k[1]), u(hist[k])})
	}
	return writeCSV(filepath.Join(opts.outputDir, "rule_pieces_hist.csv"),
		[]string{"condition", "rule_length", "cacheable_leaf_blocks", "rules"}, rows)
}

func writeTrace(opts options, m *matcher, t *tree, pieces map[prefixKey]*ownerPieces, res *traceResult) error {
	touched := make(map[prefixKey]uint64) // owner → 触れた leaf ブロック数
	for block := range res.blockPackets {
		touched[m.match(block.network)]++
	}
	type agg struct {
		packets, rejected, owners, fragmentedOwners, blocks, packetsOnFragmented, staticBlocksOfTouched uint64
	}
	var byLen [bins]agg
	hist := map[uint64][2]uint64{} // 触れたブロック数 → (rule 数, パケット数)
	var total agg
	for owner, n := range touched {
		a := &byLen[owner.length]
		pk := res.ownerPacketCount[owner]
		a.owners++
		a.blocks += n
		a.packets += pk
		if p := pieces[owner]; p != nil {
			a.staticBlocksOfTouched += p.cacheable
		}
		if isFragmented(t, owner) {
			a.fragmentedOwners++
			a.packetsOnFragmented += pk
		}
		h := hist[n]
		h[0]++
		h[1] += pk
		hist[n] = h
	}
	for owner, pk := range res.rejectedByOwner {
		byLen[owner.length].rejected += pk
	}
	rows := [][]string{}
	for l := 0; l < bins; l++ {
		a := byLen[l]
		total.packets += a.packets
		total.rejected += a.rejected
		total.owners += a.owners
		total.fragmentedOwners += a.fragmentedOwners
		total.blocks += a.blocks
		total.packetsOnFragmented += a.packetsOnFragmented
		total.staticBlocksOfTouched += a.staticBlocksOfTouched
		if a.packets == 0 && a.rejected == 0 {
			continue
		}
		rows = append(rows, []string{opts.label, strconv.Itoa(l), u(a.packets), u(a.rejected), u(a.owners), u(a.fragmentedOwners),
			u(a.blocks), f(ratio(a.blocks, a.owners)), u(a.staticBlocksOfTouched), u(a.packetsOnFragmented)})
	}
	if err := writeCSV(filepath.Join(opts.outputDir, "trace_by_owner_length.csv"),
		[]string{"condition", "owner_length", "cached_packets", "rejected_packets", "owners", "fragmented_owners",
			"touched_leaf_blocks", "blocks_per_owner", "static_leaf_blocks_of_owners", "packets_on_fragmented_owners"}, rows); err != nil {
		return err
	}
	ns := make([]uint64, 0, len(hist))
	for n := range hist {
		ns = append(ns, n)
	}
	sort.Slice(ns, func(i, j int) bool { return ns[i] < ns[j] })
	rows = rows[:0]
	for _, n := range ns {
		rows = append(rows, []string{opts.label, u(n), u(hist[n][0]), u(hist[n][1])})
	}
	if err := writeCSV(filepath.Join(opts.outputDir, "trace_pieces_hist.csv"),
		[]string{"condition", "touched_leaf_blocks", "owners", "packets"}, rows); err != nil {
		return err
	}
	return writeCSV(filepath.Join(opts.outputDir, "trace_summary.csv"),
		[]string{"condition", "packets", "rejected_packets", "rejected_share", "owners", "fragmented_owners",
			"touched_leaf_blocks", "blocks_per_owner", "packets_on_fragmented_owners_share", "min_len", "max_len"},
		[][]string{{opts.label, u(res.packets), u(res.rejectedPackets), f(ratio(res.rejectedPackets, res.packets)),
			u(total.owners), u(total.fragmentedOwners), u(total.blocks), f(ratio(total.blocks, total.owners)),
			f(ratio(total.packetsOnFragmented, res.packets)), strconv.Itoa(opts.minLen), strconv.Itoa(opts.maxLen)}})
}
