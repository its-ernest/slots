package slots_test

import (
	"fmt"
	"testing"

	"github.com/its-ernest/slots"
)

type Item struct{ ID int64; Payload [1024]byte }

var probePool slots.Pool256[Item]

var prebuilt = func(p *Item, _ *slots.TaskGroup) { p.ID++ }

func TestProbeAllocs(t *testing.T) {
	fmt.Printf("capturing closure:  %.2f allocs/op\n", testing.AllocsPerRun(1000, func() {
		probePool.With(func(p *Item, _ *slots.TaskGroup) { p.ID++ })
	}))
	fmt.Printf("prebuilt closure:   %.2f allocs/op\n", testing.AllocsPerRun(1000, func() {
		probePool.With(prebuilt)
	}))
	fmt.Printf("heap &Item{}:       %.2f allocs/op\n", testing.AllocsPerRun(1000, func() {
		p := &Item{}
		p.ID++
		_ = p
	}))
	var tg slots.TaskGroup
	fmt.Printf("TaskGroup.Go only:  %.2f allocs/op\n", testing.AllocsPerRun(1000, func() {
		tg.Go(func() {})
	}))
}
