package hub

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
)

// The state file: the switches, the auto-wake flag and compute's history,
// kept across restarts.

type savedState struct {
	AutoWoken   bool      `json:"auto_woken"`
	AutoWake    bool      `json:"wake"`
	AutoSuspend bool      `json:"suspend"`
	Host        hostState `json:"host"`
}

func (p *Power) save() {
	if p.cfg.StateFile == "" {
		return
	}
	p.saveMu.Lock()
	defer p.saveMu.Unlock()
	p.statusMu.Lock()
	host := p.host
	p.statusMu.Unlock()
	data, _ := json.Marshal(savedState{AutoWoken: p.autoWoken.Load(), AutoWake: p.autoWake.Load(), AutoSuspend: p.autoSuspend.Load(), Host: host})
	tmp := p.cfg.StateFile + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err == nil {
		os.Rename(tmp, p.cfg.StateFile)
	}
}

// load restores the state file, if there is one; a missing file keeps the
// defaults.
func (p *Power) load() error {
	if p.cfg.StateFile == "" {
		return nil
	}
	data, err := os.ReadFile(p.cfg.StateFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	st := savedState{AutoWake: true, AutoSuspend: true}
	if err := json.Unmarshal(data, &st); err != nil {
		return fmt.Errorf("%s: %w", p.cfg.StateFile, err)
	}
	p.autoWoken.Store(st.AutoWoken)
	p.autoWake.Store(st.AutoWake)
	p.autoSuspend.Store(st.AutoSuspend)
	p.host = st.Host
	return nil
}
