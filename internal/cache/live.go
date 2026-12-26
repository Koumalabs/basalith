package cache

import (
	"context"
	"fmt"
	"strconv"
	"time"
)

// SetConfig applies one setting to the running Valkey (CONFIG SET): nothing
// restarts, and valkey.conf is not written.
func (a *Admin) SetConfig(ctx context.Context, key, val string) error {
	if err := a.do(ctx, "CONFIG", "SET", key, val).Error(); err != nil {
		return fmt.Errorf("set the Valkey setting %s: %w", key, err)
	}
	return nil
}

// PauseWrites makes every client wait before it writes, for d at most; reads
// go on. ResumeWrites ends it sooner.
func (a *Admin) PauseWrites(ctx context.Context, d time.Duration) error {
	if err := a.do(ctx, "CLIENT", "PAUSE", strconv.FormatInt(d.Milliseconds(), 10), "WRITE").Error(); err != nil {
		return fmt.Errorf("pause the writes of Valkey: %w", err)
	}
	return nil
}

// ResumeWrites lets the clients write again.
func (a *Admin) ResumeWrites(ctx context.Context) error {
	if err := a.do(ctx, "CLIENT", "UNPAUSE").Error(); err != nil {
		return fmt.Errorf("resume the writes of Valkey: %w", err)
	}
	return nil
}

// Size returns the number of keys and the memory Valkey uses, in bytes.
func (a *Admin) Size(ctx context.Context) (keys, bytes int64, err error) {
	in, err := a.Info(ctx)
	return in.Keys, in.UsedMemory, err
}
