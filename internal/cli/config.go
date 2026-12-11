package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"time"
)

const defaultBaseURL = "https://api.pylingual.io"

var ErrUsage = errors.New("usage error")

var ErrHelp = errors.New("help requested")

type Config struct {
	BaseURL      string
	Concurrency  int
	Inputs       []string
	OutDir       string
	Plain        bool
	PollInterval time.Duration
	Timeout      time.Duration
}

func Parse(args []string, stderr io.Writer) (Config, error) {
	var cfg Config

	fs := flag.NewFlagSet("pylingual", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.IntVar(&cfg.Concurrency, "j", 4, "max concurrent decompilations")
	fs.StringVar(&cfg.OutDir, "o", ".", "output directory")
	fs.BoolVar(&cfg.Plain, "plain", false, "force line-based output")
	fs.DurationVar(&cfg.PollInterval, "poll-interval", 300*time.Millisecond, "polling interval")
	fs.DurationVar(&cfg.Timeout, "timeout", 60*time.Second, "HTTP request timeout")
	fs.StringVar(&cfg.BaseURL, "base-url", defaultBaseURL, "Pylingual API base URL")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: pylingual [flags] <file.pyc ... | directory ...>\n\nFlags:\n")
		fs.PrintDefaults()
	}

	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return Config{}, ErrHelp
			}
			return Config{}, ErrUsage
		}
		if fs.NArg() == 0 {
			break
		}
		cfg.Inputs = append(cfg.Inputs, fs.Arg(0))
		args = fs.Args()[1:]
	}

	if len(cfg.Inputs) == 0 {
		fs.Usage()
		return Config{}, ErrUsage
	}
	if cfg.Concurrency < 1 {
		return Config{}, fmt.Errorf("-j must be at least 1")
	}
	if cfg.PollInterval <= 0 {
		return Config{}, fmt.Errorf("--poll-interval must be positive")
	}
	if cfg.Timeout <= 0 {
		return Config{}, fmt.Errorf("--timeout must be positive")
	}
	if cfg.BaseURL == "" {
		return Config{}, fmt.Errorf("--base-url must not be empty")
	}

	return cfg, nil
}
