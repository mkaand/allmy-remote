//go:build linux

package media

import (
	"bytes"
	"context"
	"fmt"
	"image/jpeg"
	"os"
	"runtime"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/mkaand/allmy-remote/internal/capture"
)

type processSample struct {
	cpu  float64
	rss  uint64
	heap uint64
	gr   int
}

func sampleProcess(t *testing.T) processSample {
	t.Helper()
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		t.Fatal(err)
	}
	var total, resident uint64
	if _, err := fmt.Sscan(string(raw), &total, &resident); err != nil {
		t.Fatal(err)
	}
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	return processSample{
		cpu:  float64(usage.Utime.Sec+usage.Stime.Sec) + float64(usage.Utime.Usec+usage.Stime.Usec)/1e6,
		rss:  resident * uint64(os.Getpagesize()),
		heap: mem.HeapAlloc,
		gr:   runtime.NumGoroutine(),
	}
}

func percentile(values []float64, fraction float64) float64 {
	slices.Sort(values)
	return values[int(float64(len(values)-1)*fraction)]
}

// Synthetic process-level measurements, not physical desktop capture or
// browser display latency. All peers share one Linux CI process. Never apply
// NUC-specific CPU/working-set acceptance thresholds to these numbers.
func TestSyntheticRelayPerformance(t *testing.T) {
	if os.Getenv("ALLMY_MEDIA_PERF") != "1" {
		t.Skip("dedicated non-race CI performance step")
	}
	const duration = 30 * time.Second
	const recovery = 5 * time.Second
	before := sampleProcess(t)
	f := newFixture(t)
	agent, viewer := f.connect(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		// The sender must read to service WebSocket ping/pong.
		_, _, _ = agent.Read(ctx)
	}()
	start := time.Now()
	activeStart := sampleProcess(t)
	var ages, encodes []float64
	var payloadTotal uint64
	var maxPayload int
	var rssTotal, heapTotal, rssPeak, heapPeak uint64
	var samples uint64
	encoder := new(capture.Encoder)
	pixels := make([]byte, MaxWidth*MaxHeight*4)
	msg := make([]byte, MaxMessageSize)
	var seq uint64
	var nextSample time.Time
	for time.Since(start) < duration {
		frameStart := time.Now()
		seq++
		for y := 0; y < MaxHeight; y++ {
			for x := 0; x < MaxWidth; x++ {
				i := (y*MaxWidth + x) * 4
				pixels[i] = byte(x + int(seq))
				pixels[i+1] = byte(y + int(seq)*3)
				pixels[i+2] = byte((x ^ y) + int(seq))
			}
		}
		encodeStart := time.Now()
		err := encoder.Encode(capture.Frame{Width: MaxWidth, Height: MaxHeight, Pixels: pixels}, func(frame capture.EncodedFrame) error {
			encodes = append(encodes, float64(time.Since(encodeStart))/float64(time.Millisecond))
			h, err := MarshalHeader(Header{Sequence: seq, Width: uint16(frame.Width), Height: uint16(frame.Height), Length: uint32(len(frame.JPEG))})
			if err != nil {
				return err
			}
			copy(msg, h[:])
			copy(msg[HeaderSize:], frame.JPEG)
			payloadTotal += uint64(len(frame.JPEG))
			maxPayload = max(maxPayload, len(frame.JPEG))
			writeCtx, stop := context.WithTimeout(ctx, WriteTimeout)
			defer stop()
			return agent.Write(writeCtx, websocket.MessageBinary, msg[:HeaderSize+len(frame.JPEG)])
		})
		if err != nil {
			t.Fatal("synthetic encoder/send failed")
		}
		data := readBinary(t, viewer)
		h, payload, err := ParseFrame(data)
		if err != nil || h.Sequence != seq || h.Width != MaxWidth || h.Height != MaxHeight {
			t.Fatal("synthetic frame metadata mismatch")
		}
		config, err := jpeg.DecodeConfig(bytes.NewReader(payload))
		if err != nil || config.Width != int(h.Width) || config.Height != int(h.Height) {
			t.Fatal("synthetic JPEG geometry mismatch")
		}
		if _, err := jpeg.Decode(bytes.NewReader(payload)); err != nil {
			t.Fatal("synthetic JPEG decode failed")
		}
		ages = append(ages, float64(time.Since(frameStart))/float64(time.Millisecond))
		acknowledge(t, viewer, seq)
		if time.Now().After(nextSample) {
			s := sampleProcess(t)
			samples++
			rssTotal += s.rss
			heapTotal += s.heap
			rssPeak = max(rssPeak, s.rss)
			heapPeak = max(heapPeak, s.heap)
			nextSample = time.Now().Add(time.Second)
		}
		if remaining := 100*time.Millisecond - time.Since(frameStart); remaining > 0 {
			time.Sleep(remaining)
		}
	}
	activeEnd := sampleProcess(t)
	elapsed := time.Since(start).Seconds()
	if seq == 0 || samples == 0 || uint64(len(ages)) != seq || signalClosed(f.s.Done) {
		t.Fatal("synthetic session did not complete")
	}
	t.Logf("SYNTHETIC ACTIVE duration=%.2fs frames=%d fps=%.2f payload_mean=%.1fKiB payload_max=%.1fKiB payload_mbps=%.3f", elapsed, seq, float64(seq)/elapsed, float64(payloadTotal)/float64(seq)/1024, float64(maxPayload)/1024, float64(payloadTotal)*8/elapsed/1e6)
	t.Logf("SYNTHETIC timing_ms encode_p50=%.2f encode_p95=%.2f encode_max=%.2f generate_to_decode_p50=%.2f generate_to_decode_p95=%.2f generate_to_decode_max=%.2f", percentile(encodes, .5), percentile(encodes, .95), encodes[len(encodes)-1], percentile(ages, .5), percentile(ages, .95), ages[len(ages)-1])
	t.Logf("COMBINED PROCESS samples=%d cpu_one_core=%.3f%% cpu_logical_normalized=%.3f%% rss_mean=%.2fMiB rss_peak=%.2fMiB heap_mean=%.2fMiB heap_peak=%.2fMiB", samples, (activeEnd.cpu-activeStart.cpu)/elapsed*100, (activeEnd.cpu-activeStart.cpu)/elapsed*100/float64(runtime.NumCPU()), float64(rssTotal)/float64(samples)/(1<<20), float64(rssPeak)/(1<<20), float64(heapTotal)/float64(samples)/(1<<20), float64(heapPeak)/(1<<20))
	stopStart := time.Now()
	f.h.StopDevice(f.s.Binding.Device)
	waitSignal(t, f.s.Done)
	f.h.Close()
	cancel()
	waitSignal(t, readerDone)
	_ = agent.CloseNow()
	_ = viewer.CloseNow()
	f.server.Close()
	clear(pixels)
	clear(msg)
	pixels, msg, encoder = nil, nil, nil
	stopDuration := time.Since(stopStart)
	recoveryStart := sampleProcess(t)
	time.Sleep(recovery)
	after := sampleProcess(t)
	t.Logf("SYNTHETIC RECOVERY shutdown_ms=%.2f recovery=%s rss_before=%.2fMiB rss_active_end=%.2fMiB rss_after=%.2fMiB heap_before=%.2fMiB heap_after=%.2fMiB goroutines_before=%d after=%d cpu_one_core=%.3f%%", float64(stopDuration)/float64(time.Millisecond), recovery, float64(before.rss)/(1<<20), float64(activeEnd.rss)/(1<<20), float64(after.rss)/(1<<20), float64(before.heap)/(1<<20), float64(after.heap)/(1<<20), before.gr, after.gr, (after.cpu-recoveryStart.cpu)/recovery.Seconds()*100)
	if len(f.h.pairs) != 0 {
		t.Fatal("session remained after shutdown")
	}
	t.Log("No forced GC or working-set trim; synthetic timings and resource counters are observations, not real-device acceptance or proof of leak absence.")
}
