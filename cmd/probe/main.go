// Probe measures how well snapshots taken every so often attribute traffic,
// against snapshots taken as fast as the kernel answers, which miss next to
// nothing.
package main

import (
	"context"
	"flag"
	"fmt"
	"time"

	"flowtally/internal/kernel"
	"flowtally/internal/mihomo"
	"flowtally/internal/tally"
)

const fast = 20 * time.Millisecond

var base = time.Unix(1_700_000_000, 0)

func byHost(l tally.Ledger) (m map[string]int64, total, unattributed int64) {
	m = map[string]int64{}
	for k, c := range l {
		n := c.Upload + c.Download
		total += n
		if k.Kind == tally.Unattributed {
			unattributed += n
			m["\x00unattributed"] += n
		} else {
			m[k.Host+"|"+k.Node] += n
		}
	}
	return
}

func run(snaps []*kernel.Snapshot, every int, noTails bool, memory time.Duration) tally.Ledger {
	tr, l := tally.NewTracker(), tally.Ledger{}
	tr.NoTails, tr.TailMemory = noTails, memory
	at := func(i int) time.Time { return base.Add(time.Duration(i) * fast) }
	for i := 0; i < len(snaps); i += every {
		tr.ApplyAt(snaps[i], at(i), l)
	}
	// The last snapshot ends every run at the same moment.
	if (len(snaps)-1)%every != 0 {
		tr.ApplyAt(snaps[len(snaps)-1], at(len(snaps)-1), l)
	}
	return l
}

func main() {
	dur := flag.Duration("for", 150*time.Second, "")
	flag.Parse()
	ctx := context.Background()
	c := mihomo.NewLocal(mihomo.Discover()[0])

	var snaps []*kernel.Snapshot
	start := time.Now()
	next := start
	for time.Since(start) < *dur {
		s, err := c.Snapshot(ctx)
		if err != nil {
			panic(err)
		}
		snaps = append(snaps, s)
		next = next.Add(fast)
		time.Sleep(time.Until(next))
	}
	step := time.Since(start) / time.Duration(len(snaps))
	fmt.Printf("%d snapshots, one every %s\n", len(snaps), step.Round(time.Millisecond))

	truth, total, un := byHost(run(snaps, 1, false, 0))
	fmt.Printf("at full rate: %d bytes, %.2f%% to no one\n\n", total, 100*float64(un)/float64(max(total, 1)))
	fmt.Printf("%-10s %-14s %14s %14s\n", "interval", "tails", "to no one", "to the wrong")
	type variant struct {
		name    string
		noTails bool
		memory  time.Duration
	}
	for _, every := range []int{25, 50, 100, 250} {
		for _, v := range []variant{{"to no one", true, 0}, {"last interval", false, 0}, {"memory 1s", false, time.Second},
			{"memory 3s", false, 3 * time.Second}, {"memory 10s", false, 10 * time.Second}} {
			got, _, un := byHost(run(snaps, every, v.noTails, v.memory))
			// Bytes booked to a host beyond what it carried are booked to
			// the wrong one.
			var wrong int64
			for h, n := range got {
				if h != "\x00unattributed" && n > truth[h] {
					wrong += n - truth[h]
				}
			}
			fmt.Printf("%-10s %-14s %13.2f%% %13.2f%%\n", (time.Duration(every) * step).Round(10*time.Millisecond), v.name,
				100*float64(un)/float64(max(total, 1)), 100*float64(wrong)/float64(max(total, 1)))
		}
	}
}
