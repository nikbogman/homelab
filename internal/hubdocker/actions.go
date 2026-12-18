package hubdocker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Action is one thing the agent did, or one connection its firewall blocked.
type Action struct {
	At     time.Time `json:"at"`
	Kind   string    `json:"kind"` // cmd, edit, net, session or blocked
	Title  string    `json:"title"`
	Detail string    `json:"detail,omitempty"`
}

const (
	actionsKept = 48 * time.Hour // like compute's events
	maxActions  = 100
	// The hook's log in the agent's home volume (deploys hub/agent/homelab-hook.js).
	actionsFile = ".claude/homelab-actions.jsonl"
	tailBytes   = 64 << 10
	// The firewall's LOG prefix (deploys hub/agent/compose.yml).
	blockedPrefix = "agent-blocked: "
)

// actions merges the hook's log and the firewall's blocked packets from hub's
// kernel log: the newest maxActions within actionsKept, oldest first.
func (w *Watch) actions(ctx context.Context, now time.Time) []Action {
	var out []Action
	// Run and Control both read, so home is under mu.
	w.mu.Lock()
	home := w.home
	w.mu.Unlock()
	if home == "" {
		if b, err := w.run(ctx, "docker", "volume", "inspect", "--format", "{{.Mountpoint}}", homeVolume); err == nil {
			home = strings.TrimSpace(string(b))
			w.mu.Lock()
			w.home = home
			w.mu.Unlock()
		}
	}
	if home != "" {
		out = append(out, hookLog(tail(home+"/"+actionsFile, tailBytes))...)
	}
	journal, _ := w.run(ctx, "journalctl", "-k", "-g", blockedPrefix, "--since", "-48h", "-o", "json", "--no-pager", "-n", "500")
	out = append(out, blocked(journal)...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	for len(out) > 0 && now.Sub(out[0].At) > actionsKept {
		out = out[1:]
	}
	if len(out) > maxActions {
		out = out[len(out)-maxActions:]
	}
	return out
}

// tail is the file's last n bytes, from the first whole line.
func tail(path string, n int64) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	size, _ := f.Seek(0, io.SeekEnd)
	from := max(0, size-n)
	b := make([]byte, size-from)
	if _, err := f.ReadAt(b, from); err != nil && err != io.EOF {
		return nil
	}
	if from > 0 {
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		}
	}
	return b
}

func hookLog(b []byte) []Action {
	var out []Action
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var a Action
		if json.Unmarshal(sc.Bytes(), &a) == nil && !a.At.IsZero() && a.Kind != "" && a.Kind != "blocked" {
			out = append(out, a)
		}
	}
	return out
}

// multicast is a multicast or broadcast address: 224.0.0.0/4 or 255.255.255.255.
func multicast(ip string) bool {
	first, _, _ := strings.Cut(ip, ".")
	n, err := strconv.Atoi(first)
	return err == nil && (n >= 224 && n <= 239 || ip == "255.255.255.255")
}

// blocked reads journalctl -o json lines of the firewall's LOG rule. A
// refused TCP connect logs once per SYN retry, so the same destination within
// a minute is one Action.
func blocked(journal []byte) []Action {
	var out []Action
	last := map[string]time.Time{}
	sc := bufio.NewScanner(bytes.NewReader(journal))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var e struct {
			At      string          `json:"__REALTIME_TIMESTAMP"`
			Message json.RawMessage `json:"MESSAGE"`
		}
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		var msg string
		if json.Unmarshal(e.Message, &msg) != nil { // journald sends non-UTF-8 as a byte array
			var raw []byte
			if json.Unmarshal(e.Message, &raw) != nil {
				continue
			}
			msg = string(raw)
		}
		us, err := strconv.ParseInt(e.At, 10, 64)
		if err != nil || !strings.Contains(msg, blockedPrefix) {
			continue
		}
		f := map[string]string{}
		for _, kv := range strings.Fields(msg[strings.Index(msg, blockedPrefix)+len(blockedPrefix):]) {
			if k, v, ok := strings.Cut(kv, "="); ok {
				f[k] = v
			}
		}
		if multicast(f["DST"]) {
			continue // the container's own name lookups (LLMNR, mDNS), not the agent
		}
		title := "connect " + f["DST"]
		switch {
		case f["DPT"] != "":
			title += ":" + f["DPT"]
		case f["PROTO"] == "ICMP":
			title = "ping " + f["DST"]
		}
		at := time.UnixMicro(us)
		if prev, ok := last[title]; ok && at.Sub(prev) < time.Minute {
			continue
		}
		last[title] = at
		out = append(out, Action{At: at, Kind: "blocked", Title: title, Detail: "blocked by the sandbox firewall"})
	}
	return out
}
