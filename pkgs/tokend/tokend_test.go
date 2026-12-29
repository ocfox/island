package main

import (
	"testing"
	"time"
)

func TestParseProtoFieldsOverflowDoesNotPanic(t *testing.T) {
	// Field 1, wire type 2 (tag 0x0a), varint length >= 2^63 (would overflow int on 64-bit)
	malformed := []byte{0x0a, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01}
	v, b := parseProtoFields(malformed)
	if len(v) != 0 || len(b) != 0 {
		t.Fatalf("expected empty maps for malformed proto, got v=%v b=%v", v, b)
	}
}

func TestParseProtoFieldsSkipsFixedWireTypes(t *testing.T) {
	// Field 1 wire type 1 (8 bytes) + Field 2 wire type 0 (varint 42)
	buf := []byte{
		(1 << 3) | 1, 1, 2, 3, 4, 5, 6, 7, 8,
		(2 << 3) | 0, 42,
	}
	v, _ := parseProtoFields(buf)
	if v[2] != 42 {
		t.Fatalf("expected field 2 = 42, got %d", v[2])
	}
}

func TestAggregateAtTimezoneConsistency(t *testing.T) {
	loc := time.FixedZone("UTC+8", 8*3600)
	now := time.Date(2026, 12, 7, 1, 0, 0, 0, loc)
	// Event is 2026-12-06 16:30 UTC == 2026-12-07 00:30 UTC+8 (today in local tz!)
	evTime := time.Date(2026, 12, 6, 16, 30, 0, 0, time.UTC)

	payload := aggregateAt([]RawUsageEvent{
		{
			Tool:      "claude",
			Model:     "claude-sonnet-4-5",
			Timestamp: evTime,
			Stats:     TokenStats{Total: 100, Input: 60, Output: 40},
		},
	}, now)

	if payload.Summary.Today.Total != 100 {
		t.Fatalf("expected Today.Total=100, got %d", payload.Summary.Today.Total)
	}
	lastDay := payload.Daily[len(payload.Daily)-1]
	if lastDay.Date != "2026-12-07" || lastDay.Total != 100 {
		t.Fatalf("expected last daily bucket 2026-12-07 with Total=100, got %+v", lastDay)
	}
}
