package clock

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"syscall"
	"time"
)

const (
	historyName = "forklab-clock.jsonl"
	minStep     = time.Millisecond
)

// Settings records the immutable clock and validator identity of a staged rehearsal.
type Settings struct {
	ChainID   string                 `json:"chain_id"`
	Height    int64                  `json:"first_height"`
	Time      time.Time              `json:"first_time"`
	Addresses [validatorCount]string `json:"validator_addresses"`
	Rate      int                    `json:"rate"`
}

type stamp struct {
	Height int64     `json:"vote_height"`
	Time   time.Time `json:"timestamp"`
}

type history struct {
	file     *os.File
	config   Settings
	stop     context.CancelCauseFunc
	mu       sync.Mutex
	times    []time.Time
	origin   time.Time
	base     time.Time
	writeErr error
}

func openHistory(path string, config Settings, stop context.CancelCauseFunc) (*history, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, err
	}
	c := &history{file: file, config: config, stop: stop}
	if err := c.restore(); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("clock history %s: %w", path, err)
	}
	return c, nil
}

func (c *history) restore() error {
	info, err := c.file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || !owned(info) {
		return errors.New("expected a private regular file owned by the lab user")
	}
	if err := syscall.Flock(int(c.file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("lock signer history (only one signer may run per lab): %w", err)
	}

	reader := bufio.NewReader(c.file)
	var offset int64
	for {
		line, err := reader.ReadSlice('\n')
		if errors.Is(err, io.EOF) {
			if len(line) != 0 {
				if err := c.file.Truncate(offset); err != nil {
					return err
				}
				if err := c.file.Sync(); err != nil {
					return err
				}
			}
			break
		}
		if err != nil {
			return err
		}
		if offset == 0 {
			var stored Settings
			if err := json.Unmarshal(line, &stored); err != nil {
				return err
			}
			stored.Time = stored.Time.UTC()
			if stored != c.config {
				return errors.New("settings do not match the staged rehearsal")
			}
		} else {
			var entry stamp
			if err := json.Unmarshal(line, &entry); err != nil {
				return err
			}
			last := c.last()
			if entry.Height <= last.Height || entry.Height-last.Height != 1 || entry.Time.Before(last.Time.Add(minStep)) {
				return fmt.Errorf("invalid clock record at vote height %d", entry.Height)
			}
			c.times = append(c.times, entry.Time.UTC())
		}
		offset += int64(len(line))
	}
	return nil
}

func (c *history) initHeader(dataDir *os.File) error {
	info, err := c.file.Stat()
	if err != nil || info.Size() != 0 {
		return err
	}
	if err := c.append(c.config); err != nil {
		return err
	}
	return dataDir.Sync()
}

func (c *history) append(record any) error {
	if err := json.NewEncoder(c.file).Encode(record); err != nil {
		return err
	}
	return c.file.Sync()
}

func (c *history) last() stamp {
	if n := len(c.times); n > 0 {
		return stamp{Height: c.config.Height + int64(n-1), Time: c.times[n-1]}
	}
	return stamp{Height: c.config.Height - 1, Time: c.config.Time}
}

func (c *history) allowsProposal(height int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return height >= c.config.Height && height-c.last().Height <= 1
}

func (c *history) voteTime(height int64) (time.Time, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.writeErr != nil {
		return time.Time{}, c.writeErr
	}
	last := c.last()
	switch {
	case height < c.config.Height || height-last.Height > 1:
		return time.Time{}, fmt.Errorf("vote height %d is outside the local clock history", height)
	case height <= last.Height:
		return c.times[height-c.config.Height], nil
	}

	now := time.Now()
	next := last.Time.Add(minStep)
	if c.origin.IsZero() {
		c.origin, c.base = now, next
	} else {
		elapsed := now.Sub(c.origin)
		rate := int64(c.config.Rate)
		// Scaling the two parts separately avoids time.Duration overflow at high rates.
		running := time.Unix(c.base.Unix()+int64(elapsed/time.Second)*rate,
			int64(c.base.Nanosecond())+int64(elapsed%time.Second)*rate).UTC()
		if running.After(next) {
			next = running
		}
	}
	if err := c.append(stamp{Height: height, Time: next}); err != nil {
		c.writeErr = fmt.Errorf("persist virtual vote time for height %d: %w", height, err)
		c.stop(c.writeErr)
		return time.Time{}, c.writeErr
	}
	c.times = append(c.times, next)
	return next, nil
}
