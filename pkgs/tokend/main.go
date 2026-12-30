package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
	"time"
)

func getEnv(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}

func readSecret(secretFlag, secretFileFlag string) string {
	if secretFlag != "" {
		return secretFlag
	}
	file := secretFileFlag
	if file == "" {
		file = os.Getenv("TOKEND_SECRET_FILE")
	}
	if file != "" {
		data, err := os.ReadFile(file)
		if err == nil {
			return strings.TrimSpace(string(data))
		}
		log.Printf("warning: failed to read secret file %s: %v", file, err)
	}
	return os.Getenv("TOKEND_SECRET")
}

func runCollect(homeDir string) Payload {
	var allEvents []RawUsageEvent
	for _, scanner := range []struct {
		name string
		fn   func(string) ([]RawUsageEvent, error)
	}{
		{"opencode", scanOpenCode},
		{"claude", scanClaude},
		{"codex", scanCodex},
		{"antigravity", scanAntigravity},
	} {
		events, err := scanner.fn(homeDir)
		if err != nil {
			log.Printf("[%s] scan error: %v", scanner.name, err)
			continue
		}
		allEvents = append(allEvents, events...)
	}
	return aggregate(allEvents)
}

func main() {
	endpointFlag := flag.String("endpoint", getEnv("TOKEND_ENDPOINT", ""), "Destination HTTP endpoint (e.g. https://s4r.in/api/tokens)")
	secretFlag := flag.String("secret", "", "Bearer secret for authentication")
	secretFileFlag := flag.String("secret-file", "", "Path to file containing Bearer secret")
	_ = flag.Bool("once", true, "Collect and push once, then exit (default)")
	printFlag := flag.Bool("print", false, "Print JSON payload to stdout and exit without pushing")
	flag.Parse()

	homeDir, err := os.UserHomeDir()
	if err != nil {
		log.Fatalf("failed to get user home directory: %v", err)
	}

	start := time.Now()
	payload := runCollect(homeDir)
	duration := time.Since(start)

	if *printFlag {
		data, _ := json.MarshalIndent(payload, "", "  ")
		fmt.Println(string(data))
		return
	}

	if *endpointFlag == "" {
		log.Printf("collected in %v: total=%d (today=%d), no endpoint configured",
			duration, payload.Summary.AllTime.Total, payload.Summary.Today.Total)
		return
	}

	secret := readSecret(*secretFlag, *secretFileFlag)
	if err := pushPayload(*endpointFlag, secret, payload); err != nil {
		log.Fatalf("push to %s failed: %v", *endpointFlag, err)
	}
	log.Printf("pushed in %v (today: %d, all_time: %d)",
		duration, payload.Summary.Today.Total, payload.Summary.AllTime.Total)
}
