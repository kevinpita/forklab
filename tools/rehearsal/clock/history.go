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
	ChainID     string                 `json:"chain_id"`
	FirstHeight int64                  `json:"first_height"`
	FirstTime   time.Time              `json:"first_time"`
	Addresses   [validatorCount]string `json:"validator_addresses"`
	Rate        int                    `json:"rate"`
}

type stamp struct {
	Height int64     `json:"vote_height"`
	Time   time.Time `json:"timestamp"`
}

type clockHistory struct {
	file          *os.File
	config        Settings
	stop          context.CancelCauseFunc
	mu            sync.Mutex
	times         []time.Time
	wallOrigin    time.Time
	virtualOrigin time.Time
	writeErr      error
}

func openHistory(path string, config Settings, stop context.CancelCauseFunc) (*clockHistory, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, err
	}
	h := &clockHistory{file: file, config: config, stop: stop}
	if err := h.restore(); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("clock history %s: %w", path, err)
	}
	return h, nil
}

func (h *clockHistory) restore() error {
	info, err := h.file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || !owned(info) {
		return errors.New("expected a private regular file owned by the lab user")
	}
	if err := syscall.Flock(int(h.file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("lock signer history (only one signer may run per lab): %w", err)
	}

	reader := bufio.NewReader(h.file)
	var offset int64
	for {
		line, err := reader.ReadSlice('\n')
		if errors.Is(err, io.EOF) {
			if len(line) != 0 {
				if err := h.file.Truncate(offset); err != nil {
					return err
				}
				if err := h.file.Sync(); err != nil {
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
			stored.FirstTime = stored.FirstTime.UTC()
			if stored != h.config {
				return errors.New("settings do not match the staged rehearsal")
			}
		} else {
			var entry stamp
			if err := json.Unmarshal(line, &entry); err != nil {
				return err
			}
			last := h.last()
			if entry.Height <= last.Height || entry.Height-last.Height != 1 || entry.Time.Before(last.Time.Add(minStep)) {
				return fmt.Errorf("invalid clock record at vote height %d", entry.Height)
			}
			h.times = append(h.times, entry.Time.UTC())
		}
		offset += int64(len(line))
	}
	return nil
}

func (h *clockHistory) initHeader(dataDir *os.File) error {
	info, err := h.file.Stat()
	if err != nil || info.Size() != 0 {
		return err
	}
	if err := h.append(h.config); err != nil {
		return err
	}
	return dataDir.Sync()
}

func (h *clockHistory) append(record any) error {
	if err := json.NewEncoder(h.file).Encode(record); err != nil {
		return err
	}
	return h.file.Sync()
}

func (h *clockHistory) last() stamp {
	if n := len(h.times); n > 0 {
		return stamp{Height: h.config.FirstHeight + int64(n-1), Time: h.times[n-1]}
	}
	return stamp{Height: h.config.FirstHeight - 1, Time: h.config.FirstTime}
}

func (h *clockHistory) allowsProposal(height int64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return height >= h.config.FirstHeight && height-h.last().Height <= 1
}

func (h *clockHistory) voteTime(height int64) (time.Time, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.writeErr != nil {
		return time.Time{}, h.writeErr
	}
	last := h.last()
	switch {
	case height < h.config.FirstHeight || height-last.Height > 1:
		return time.Time{}, fmt.Errorf("vote height %d is outside the local clock history", height)
	case height <= last.Height:
		return h.times[height-h.config.FirstHeight], nil
	}

	now := time.Now()
	next := last.Time.Add(minStep)
	if h.wallOrigin.IsZero() {
		h.wallOrigin, h.virtualOrigin = now, next
	} else {
		elapsed := now.Sub(h.wallOrigin)
		rate := int64(h.config.Rate)
		// Scaling the two parts separately avoids time.Duration overflow at high rates.
		running := time.Unix(h.virtualOrigin.Unix()+int64(elapsed/time.Second)*rate,
			int64(h.virtualOrigin.Nanosecond())+int64(elapsed%time.Second)*rate).UTC()
		if running.After(next) {
			next = running
		}
	}
	if err := h.append(stamp{Height: height, Time: next}); err != nil {
		h.writeErr = fmt.Errorf("persist virtual vote time for height %d: %w", height, err)
		h.stop(h.writeErr)
		return time.Time{}, h.writeErr
	}
	h.times = append(h.times, next)
	return next, nil
}
