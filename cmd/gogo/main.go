package main

import (
	"context"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/daFish/gogo-meta/internal/cli"
	"github.com/daFish/gogo-meta/internal/output"
	"github.com/daFish/gogo-meta/internal/version"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), interruptSignals()...)

	rootCmd := cli.NewRootCommand(version.Info())
	if err := rootCmd.ExecuteContext(ctx); err != nil {
		stop()
		for _, line := range strings.Split(err.Error(), "\n") {
			output.Error(line)
		}
		os.Exit(1)
	}
	stop()
}

// interruptSignals are the signals that let gogo finish what it must not leave
// half done. Closing the terminal sends SIGHUP, unless nohup asked to ignore it.
// SIGQUIT stays the way to end gogo at once.
func interruptSignals() []os.Signal {
	signals := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if !signal.Ignored(syscall.SIGHUP) {
		signals = append(signals, syscall.SIGHUP)
	}
	return signals
}
