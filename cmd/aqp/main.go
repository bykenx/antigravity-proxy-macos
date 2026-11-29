package main

import (
	"os"
	"strings"

	"github.com/bykenx/antigravity-proxy-macos/internal/cli"
)

func main() {
	args := make([]string, 0, len(os.Args)-1)
	for _, arg := range os.Args[1:] {
		// Finder may pass a process serial number; it is not a CLI argument.
		if strings.HasPrefix(arg, "-psn_") {
			continue
		}
		args = append(args, arg)
	}
	if exe, err := os.Executable(); err == nil && strings.Contains(exe, ".app/Contents/MacOS/") {
		if len(args) == 0 || !isKnownCommand(args[0]) {
			prefixed := []string{"launch", "--from-launcher"}
			if len(args) > 0 {
				prefixed = append(prefixed, "--")
				prefixed = append(prefixed, args...)
			}
			args = prefixed
		}
	}
	os.Exit(cli.Run(args, os.Stdout, os.Stderr))
}

func isKnownCommand(arg string) bool {
	switch arg {
	case "version", "--version", "-v", "help", "--help", "-h",
		"install", "uninstall", "launch", "daemon", "status", "doctor",
		"config", "logs", "stop":
		return true
	default:
		return false
	}
}
