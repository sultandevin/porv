package evaluation

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"porv/internal/checkout"
	traces "porv/internal/trace"
	"porv/internal/verification"
)

type Measurement struct {
	Status           verification.Status `json:"status"`
	Events           int                 `json:"events"`
	Workflows        int                 `json:"workflows"`
	VerifyMS         float64             `json:"verifyMs"`
	RSSBeforeBytes   uint64              `json:"rssBeforeBytes"`
	RSSAfterBytes    uint64              `json:"rssAfterBytes"`
	HeapBeforeBytes  uint64              `json:"heapBeforeBytes"`
	HeapAfterBytes   uint64              `json:"heapAfterBytes"`
	ExplanationBytes int                 `json:"explanationBytes"`
}

func rss() (uint64, error) {
	data, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0, fmt.Errorf("RSS snapshots require Linux /proc: %w", err)
	}
	fields := strings.Fields(string(data))
	if len(fields) < 2 {
		return 0, fmt.Errorf("Invalid process memory snapshot")
	}
	pages, err := strconv.ParseUint(fields[1], 10, 64)
	return pages * uint64(os.Getpagesize()), err
}

func Measure(path string) (Measurement, error) {
	var m Measurement
	data, err := os.ReadFile(path)
	if err != nil {
		return m, err
	}
	t, err := traces.ParseBenchmarkTrace(data)
	if err != nil {
		return m, err
	}
	p, err := checkout.Protocol()
	if err != nil {
		return m, err
	}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	rssBefore, err := rss()
	if err != nil {
		return m, err
	}
	start := time.Now()
	result := verification.Verify(p, t)
	ms := float64(time.Since(start)) / float64(time.Millisecond)
	runtime.ReadMemStats(&after)
	rssAfter, err := rss()
	if err != nil {
		return m, err
	}
	violations := []verification.Violation{}
	for _, w := range result.Workflows {
		violations = append(violations, w.Violations...)
	}
	b, err := json.Marshal(violations)
	if err != nil {
		return m, err
	}
	return Measurement{
		result.Status,
		len(t.Events),
		len(result.Workflows),
		ms,
		rssBefore,
		rssAfter,
		before.HeapAlloc,
		after.HeapAlloc,
		len(b),
	}, nil
}

func (m Measurement) Validate() error {
	if m.Status != verification.Valid && m.Status != verification.Invalid && m.Status != verification.Inconclusive ||
		m.Events < 0 ||
		m.Workflows < 0 ||
		m.VerifyMS < 0 ||
		math.IsNaN(m.VerifyMS) ||
		math.IsInf(m.VerifyMS, 0) ||
		m.ExplanationBytes < 0 {
		return fmt.Errorf("Invalid worker measurement")
	}
	return nil
}
