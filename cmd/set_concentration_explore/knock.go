package main

import (
	"bufio"
	"encoding/csv"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// knock は、bank 共有方式から「今の VPC より長い L_i の bank」か「短い L_i の bank」を外すと、どの原因のミスが戻るかを測る（#169）。
// 外した bank は、今の VPC と同じ L_i に置き換える（bank の数・way 数・容量は同じ）。
//
// hash-only・all4・no-long・no-short は、hash を bank ごとに変える。
// bank4（bank 共有方式そのもの）・no-long-same・no-short-same は、hash がどの bank も同じで、違うのは L_i だけ。
// このとき L_i が同じ bank どうしは同じ番号の set を引くので、合わせて 1 つの bank（way が足された）と同じになる。
var knockNames = []string{"hash-only", "all4", "no-long", "no-short", "bank4", "no-long-same", "no-short-same"}

// noLong は L より長い L_i を、noShort は L より短い L_i を、L に置き換える。
func noLong(ls []int, l int) []int {
	out := slices.Clone(ls)
	for i := range out {
		out[i] = min(out[i], l)
	}
	return out
}

func noShort(ls []int, l int) []int {
	out := slices.Clone(ls)
	for i := range out {
		out[i] = max(out[i], l)
	}
	return out
}

type knockRef struct {
	vpc, bank                 []int
	missVPC, missHash, miss4b uint64
}

// readKnockRef は、-cause の CSV から容量ごとの L_i とミス数を読む（L_i は選び直さず、同じものを使う）。
func readKnockRef(path string) (map[int]*knockRef, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		return nil, err
	}
	refs := map[int]*knockRef{}
	for _, r := range rows[1:] { // trace,capacity,kind,k1,k2,k3,value
		if r[2] != "misses" {
			continue
		}
		c, err := strconv.Atoi(r[1])
		if err != nil {
			return nil, err
		}
		if refs[c] == nil {
			refs[c] = &knockRef{}
		}
		var ls []int
		for _, s := range strings.Split(r[4], "+") {
			l, err := strconv.Atoi(s)
			if err != nil {
				return nil, err
			}
			ls = append(ls, l)
		}
		n, err := strconv.ParseUint(r[6], 10, 64)
		if err != nil {
			return nil, err
		}
		switch r[3] {
		case "vpc":
			refs[c].vpc, refs[c].missVPC = ls, n
		case "skew-vpcL":
			refs[c].missHash = n
		case "bank4":
			refs[c].bank, refs[c].miss4b = ls, n
		}
	}
	return refs, nil
}

func writeKnock(t *trace, name, refPath, path string, way, par int) error {
	refs, err := readKnockRef(refPath)
	if err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	fmt.Fprintln(w, "trace,capacity,kind,k1,k2,value")
	var caps []int
	for c := range refs {
		caps = append(caps, c)
	}
	slices.Sort(caps)
	sem := make(chan struct{}, par)
	stats := make([]causeStats, len(caps))
	var all sync.WaitGroup
	for i, c := range caps {
		all.Add(1)
		go func() {
			defer all.Done()
			r := refs[c]
			l := r.vpc[0]
			others := make([][]bool, len(knockNames))
			fa := make([]bool, len(t.dst))
			var wg sync.WaitGroup
			run := func(fn func()) {
				wg.Add(1)
				go func() { defer wg.Done(); sem <- struct{}{}; fn(); <-sem }()
			}
			run(func() { others[0] = bankHits(t, c, way, []int{l, l, l, l}, true) })
			run(func() { others[1] = bankHits(t, c, way, r.bank, true) })
			run(func() { others[2] = bankHits(t, c, way, noLong(r.bank, l), true) })
			run(func() { others[3] = bankHits(t, c, way, noShort(r.bank, l), true) })
			run(func() { others[4] = bankHits(t, c, way, r.bank, false) })
			run(func() { others[5] = bankHits(t, c, way, noLong(r.bank, l), false) })
			run(func() { others[6] = bankHits(t, c, way, noShort(r.bank, l), false) })
			run(func() { faEach(t, c, func(i int) { fa[i] = true }) })
			wg.Wait()
			sem <- struct{}{}
			stats[i] = runCause(t, c, way, l, fa, others)
			<-sem
			n := uint64(len(t.dst))
			if stats[i].misses != r.missVPC || n-countTrue(others[0]) != r.missHash || n-countTrue(others[4]) != r.miss4b {
				panic("前の run とミス数が合わない")
			}
		}()
	}
	all.Wait()
	for i, c := range caps {
		put := func(kind string, k1, k2 any, v uint64) {
			fmt.Fprintf(w, "%s,%d,%s,%v,%v,%d\n", name, c, kind, k1, k2, v)
		}
		put("packets", 0, 0, uint64(len(t.dst)))
		put("misses", refs[c].vpc[0], joinInts(refs[c].bank), stats[i].misses)
		for m := range cAll {
			for hb, v := range stats[i].count[m] {
				if v > 0 {
					put("cause", m, hb, v)
				}
			}
		}
		for hb, v := range stats[i].onHit {
			if v > 0 {
				put("vpchit", hb, 0, v)
			}
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}
	return f.Close()
}
