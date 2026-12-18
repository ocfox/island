package main

import (
	"fmt"
	"os"

	"github.com/ocfox/induo/internal/agent"
	"github.com/ocfox/induo/internal/cli"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "agent" {
		if err := agent.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "induo-agent: %v\n", err)
			os.Exit(1)
		}
		return
	}
	if err := cli.Run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "induo: %v\n", err)
		os.Exit(1)
	}
}
