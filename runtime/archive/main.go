package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

const phoneRoot = "/data/zsk-smart-speaker"

var taipei = time.FixedZone("Asia/Taipei", 8*60*60)

func scheduledSlot(now time.Time) string {
	local := now.In(taipei)
	switch {
	case local.Hour() >= 16:
		return local.Format("2006-01-02") + "T16"
	case local.Hour() >= 9:
		return local.Format("2006-01-02") + "T09"
	default:
		return ""
	}
}

func defaultConfig() config {
	return config{
		Journal:   filepath.Join(phoneRoot, "voice/state/voice-turns.jsonl"),
		Usage:     filepath.Join(phoneRoot, "voice/state/voice-usage.jsonl"),
		StateDir:  filepath.Join(phoneRoot, "voice/state/archive"),
		Workspace: filepath.Join(phoneRoot, "main/.picoclaw/workspace"),
	}
}

func watch(ctx context.Context, a archivist, interval time.Duration) error {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var nextTry time.Time
	var lastLoggedErr string
	for {
		now := time.Now()
		if nextTry.IsZero() || !now.Before(nextTry) {
			s, err := status(a.Config, "")
			if err == nil {
				slot := scheduledSlot(now)
				due := slot != "" && slot != s.LastSlot
				if due || s.ThresholdReached || s.Pending {
					log.Printf("整理开始 schedule=%t threshold_tokens=%d pending=%t",
						due, s.ThresholdTokens, s.Pending)
					marker := ""
					if due {
						marker = slot
					}
					// The background scheduler is independent of the voice request.
					runCtx, stop := context.WithTimeout(ctx, 4*time.Minute)
					result, runErr := a.run(runCtx, marker)
					stop()
					err = runErr
					if err == nil {
						log.Printf("整理完成 archived=%d topics=%d through=%s",
							result.Archived, len(result.Topics), result.Cursor.TurnID)
					}
				}
			}
			if err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, context.Canceled) {
				if err.Error() != lastLoggedErr {
					log.Print(err)
					lastLoggedErr = err.Error()
				}
				nextTry = time.Now().Add(2 * time.Minute)
			} else {
				lastLoggedErr = ""
				nextTry = time.Time{}
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func run(args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New("用法 sharp-archive run|watch|status|lookup [参数]")
	}
	command := args[0]
	cfg := defaultConfig()
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.StringVar(&cfg.Journal, "journal", cfg.Journal, "原始文字记录路径")
	flags.StringVar(&cfg.Usage, "usage", cfg.Usage, "供应商用量日志路径")
	flags.StringVar(&cfg.StateDir, "state", cfg.StateDir, "私人归档进度目录")
	flags.StringVar(&cfg.Workspace, "workspace", cfg.Workspace, "主 Agent 工作区")
	ca := flags.String("ca-file", filepath.Join(phoneRoot, "ca-certificates.crt"), "可信证书包")
	through := flags.String("through", "", "核对某个已归档回合 ID")
	interval := flags.Duration("interval", 30*time.Second, "定期检查间隔")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	var err error
	for _, ref := range []*string{&cfg.Journal, &cfg.Usage, &cfg.StateDir, &cfg.Workspace} {
		if *ref, err = filepath.Abs(*ref); err != nil {
			return err
		}
	}
	switch command {
	case "status":
		s, err := status(cfg, *through)
		if err != nil {
			return err
		}
		return json.NewEncoder(stdout).Encode(s)
	case "lookup":
		if flags.NArg() != 1 {
			return errors.New("lookup 需要一个话题关键词")
		}
		return lookup(cfg, stdout, flags.Arg(0))
	case "run", "watch":
	default:
		return errors.New("用法 sharp-archive run|watch|status|lookup [参数]")
	}
	if flags.NArg() != 0 || *interval < time.Second {
		return errors.New("运行参数无效")
	}
	key, err := readKey(stdin)
	if err != nil {
		return err
	}
	provider, err := newDeepSeek(key, *ca)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	a := archivist{Config: cfg, Classify: provider.classify}
	if command == "watch" {
		return watch(ctx, a, *interval)
	}
	result, err := a.run(ctx, "")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "已归档 %d 回合，%d 话题，进度 %s\n", result.Archived, len(result.Topics), result.Cursor.TurnID)
	return err
}

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}
