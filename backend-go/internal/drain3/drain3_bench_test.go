package drain3

import (
	"fmt"
	"testing"
)

// BenchmarkDrain3Train measures throughput of log template mining under sequential load.
func BenchmarkDrain3Train(b *testing.B) {
	miner, err := NewMiner(DefaultConfig())
	if err != nil {
		b.Fatalf("NewMiner: %v", err)
	}

	sampleLogs := make([]string, 100)
	for i := 0; i < 100; i++ {
		sampleLogs[i] = fmt.Sprintf("2026-10-13 14:00:%02d [ERROR] worker-%d: connection dropped after %d ms", i%60, i%10, i*15)
	}

	b.ResetTimer()
	b.ReportAllocs()

	for i := 0; i < b.N; i++ {
		logLine := sampleLogs[i%len(sampleLogs)]
		_, _, _ = miner.Train(logLine)
	}
}

// BenchmarkDrain3Match measures lookup performance of matching incoming lines against existing clusters.
func BenchmarkDrain3Match(b *testing.B) {
	miner, err := NewMiner(DefaultConfig())
	if err != nil {
		b.Fatalf("NewMiner: %v", err)
	}

	// Seed with clusters
	for i := 0; i < 50; i++ {
		_, _, _ = miner.Train(fmt.Sprintf("2026-10-13 14:00:%02d [INFO] user-%d authenticated successfully", i%60, i))
	}

	testLine := "2026-10-13 14:00:25 [INFO] user-42 authenticated successfully"

	b.ResetTimer()
	b.ReportAllocs()

	for i := 0; i < b.N; i++ {
		_, _, _, _ = miner.Match(testLine)
	}
}

// BenchmarkDrain3MaskedTrain measures training throughput with multi-label masked templates.
func BenchmarkDrain3MaskedTrain(b *testing.B) {
	cfg := DefaultConfig()
	cfg.MaskingInstructions = BuildMaskingInstructions(defaultMaskRulesForTest())
	miner, err := NewMiner(cfg)
	if err != nil {
		b.Fatalf("NewMiner: %v", err)
	}

	sampleLogs := make([]string, 100)
	for i := 0; i < 100; i++ {
		sampleLogs[i] = fmt.Sprintf(
			"2026-10-13 14:00:%02d POST /api/v1/orders from 10.0.%d.%d status 201 in %dms req=abc12345-1234-5678-9abc-%012d",
			i%60, i%10, (i%250)+1, i+5, i,
		)
	}

	b.ResetTimer()
	b.ReportAllocs()

	for i := 0; i < b.N; i++ {
		_, _, _ = miner.Train(sampleLogs[i%len(sampleLogs)])
	}
}

// BenchmarkDrain3MaskedMatch measures lookup throughput with multi-label masked templates.
func BenchmarkDrain3MaskedMatch(b *testing.B) {
	cfg := DefaultConfig()
	cfg.MaskingInstructions = BuildMaskingInstructions(defaultMaskRulesForTest())
	miner, err := NewMiner(cfg)
	if err != nil {
		b.Fatalf("NewMiner: %v", err)
	}

	for i := 0; i < 50; i++ {
		_, _, _ = miner.Train(fmt.Sprintf(
			"2026-10-13 14:00:%02d GET /api/v1/items from 10.0.0.%d status 200 in %dms req=abc12345-1234-5678-9abc-%012d",
			i%60, (i%250)+1, i+1, i,
		))
	}

	testLine := "2026-10-13 14:00:25 GET /api/v1/items from 10.0.0.42 status 200 in 18ms req=abc12345-1234-5678-9abc-000000000042"

	b.ResetTimer()
	b.ReportAllocs()

	for i := 0; i < b.N; i++ {
		_, _, _, _ = miner.Match(testLine)
	}
}

// BenchmarkDrain3ExtraDelimitersMatch measures lookup throughput with masked templates and ExtraDelimiters.
func BenchmarkDrain3ExtraDelimitersMatch(b *testing.B) {
	cfg := DefaultConfig()
	cfg.ExtraDelimiters = []string{"=", `[,;]+`}
	cfg.MaskingInstructions = BuildMaskingInstructions(defaultMaskRulesForTest())
	miner, err := NewMiner(cfg)
	if err != nil {
		b.Fatalf("NewMiner: %v", err)
	}

	for i := 0; i < 50; i++ {
		_, _, _ = miner.Train(fmt.Sprintf(
			"ts=2026-10-13 14:00:%02d,method=GET,ip=10.0.0.%d;status=200,dur=%dms",
			i%60, (i%250)+1, i+1,
		))
	}

	testLine := "ts=2026-10-13 14:00:25,method=GET,ip=10.0.0.42;status=200,dur=18ms"

	b.ResetTimer()
	b.ReportAllocs()

	for i := 0; i < b.N; i++ {
		_, _, _, _ = miner.Match(testLine)
	}
}
