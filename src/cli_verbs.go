package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ThreadInfo is one chat as the thread list reports it.
type ThreadInfo struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// resolveThreadRef names one chat from a reference: the exact id, or a unique
// prefix of it. Ambiguity lists the candidates instead of guessing.
func resolveThreadRef(threads []ThreadInfo, want string) (ThreadInfo, error) {
	want = strings.TrimSpace(want)
	if want == "" {
		return ThreadInfo{}, fmt.Errorf("chat reference required")
	}
	for _, t := range threads {
		if t.ID == want {
			return t, nil
		}
	}
	var hits []ThreadInfo
	for _, t := range threads {
		if strings.HasPrefix(t.ID, want) {
			hits = append(hits, t)
		}
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return ThreadInfo{}, fmt.Errorf("no chat matches %q", want)
	default:
		var names []string
		for _, h := range hits {
			names = append(names, h.ID)
		}
		sort.Strings(names)
		return ThreadInfo{}, fmt.Errorf("%q matches %d chats: %s", want, len(hits), strings.Join(names, ", "))
	}
}

// verbClient is the small HTTP surface the command verbs need.
type verbClient struct {
	base   string
	secret string
	http   *http.Client
}

func newVerbClient(base, secret string) (*verbClient, error) {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		return nil, fmt.Errorf("--connect is required for this command")
	}
	if strings.TrimSpace(secret) == "" {
		return nil, fmt.Errorf("--access-secret is required")
	}
	return &verbClient{base: base, secret: secret, http: &http.Client{Timeout: 30 * time.Second}}, nil
}

func (c *verbClient) do(ctx context.Context, method, path string, body any, out any) error {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = strings.NewReader(string(b))
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rdr)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.secret)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("%s %s: %s", method, path, strings.TrimSpace(string(raw)))
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("%s %s: %w", method, path, err)
		}
	}
	return nil
}

func (c *verbClient) threads(ctx context.Context) ([]ThreadInfo, error) {
	var body struct {
		Threads []ThreadInfo `json:"threads"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/threads", nil, &body); err != nil {
		return nil, err
	}
	return body.Threads, nil
}

func (c *verbClient) resolve(ctx context.Context, ref string) (ThreadInfo, error) {
	threads, err := c.threads(ctx)
	if err != nil {
		return ThreadInfo{}, err
	}
	return resolveThreadRef(threads, ref)
}

func (c *verbClient) approvals(ctx context.Context) ([]map[string]any, error) {
	var body struct {
		Approvals []map[string]any `json:"approvals"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/approvals", nil, &body); err != nil {
		return nil, err
	}
	return body.Approvals, nil
}

func (c *verbClient) session(ctx context.Context, threadID string) (map[string]any, error) {
	var body map[string]any
	path := "/api/session?limit=1&thread=" + threadQuery(threadID)
	if err := c.do(ctx, http.MethodGet, path, nil, &body); err != nil {
		return nil, err
	}
	return body, nil
}

func threadQuery(id string) string {
	return strings.ReplaceAll(strings.TrimSpace(id), " ", "%20")
}

// runVerb executes one command verb. handled is false when the first argument
// is not a verb, so the flag-driven modes keep working unchanged.
func runVerb(args []string, out, errOut io.Writer) (handled bool, err error) {
	if len(args) == 0 {
		return false, nil
	}
	verb := args[0]
	switch verb {
	case "ls", "send", "stop", "wait", "approvals", "approve", "attach":
	default:
		return false, nil
	}
	fs := newVerbFlags()
	if err := fs.Parse(args[1:]); err != nil {
		return true, err
	}
	client, err := newVerbClient(fs.f.connect, fs.f.secret)
	if err != nil {
		return true, err
	}
	ctx := context.Background()
	rest := fs.Args()
	switch verb {
	case "ls":
		return true, verbLs(ctx, client, out, fs.f.json)
	case "send":
		if len(rest) < 2 {
			return true, fmt.Errorf("usage: keimling send <chat> <text> [--connect url] [--access-secret s]")
		}
		t, err := client.resolve(ctx, rest[0])
		if err != nil {
			return true, err
		}
		text := strings.Join(rest[1:], " ")
		if err := client.do(ctx, http.MethodPost, "/api/message", map[string]any{"text": text, "thread_id": t.ID}, nil); err != nil {
			return true, err
		}
		fmt.Fprintf(out, "%s: sent\n", t.ID)
		return true, nil
	case "stop":
		if len(rest) != 1 {
			return true, fmt.Errorf("usage: keimling stop <chat>")
		}
		t, err := client.resolve(ctx, rest[0])
		if err != nil {
			return true, err
		}
		if err := client.do(ctx, http.MethodPost, "/api/stop?thread="+threadQuery(t.ID), nil, nil); err != nil {
			return true, err
		}
		fmt.Fprintf(out, "%s: stopped\n", t.ID)
		return true, nil
	case "approvals":
		list, err := client.approvals(ctx)
		if err != nil {
			return true, err
		}
		if fs.f.json {
			b, _ := json.MarshalIndent(list, "", "  ")
			fmt.Fprintln(out, string(b))
			return true, nil
		}
		if len(list) == 0 {
			fmt.Fprintln(out, "nothing waiting")
			return true, nil
		}
		for _, a := range list {
			fmt.Fprintf(out, "%s  %s  %s\n", str(a["thread_id"]), str(a["tool"]), str(a["reason"]))
		}
		return true, nil
	case "approve":
		if len(rest) != 1 {
			return true, fmt.Errorf("usage: keimling approve <chat> [--deny]")
		}
		t, err := client.resolve(ctx, rest[0])
		if err != nil {
			return true, err
		}
		if err := client.do(ctx, http.MethodPost, "/api/approve", map[string]any{"thread_id": t.ID, "allow": !fs.f.deny}, nil); err != nil {
			return true, err
		}
		fmt.Fprintf(out, "%s: %s\n", t.ID, map[bool]string{true: "allowed", false: "denied"}[!fs.f.deny])
		return true, nil
	case "wait":
		if len(rest) != 1 {
			return true, fmt.Errorf("usage: keimling wait <chat> [--timeout seconds]")
		}
		t, err := client.resolve(ctx, rest[0])
		if err != nil {
			return true, err
		}
		return true, verbWait(ctx, client, out, t.ID, fs.f.timeout)
	case "attach":
		if len(rest) != 1 {
			return true, fmt.Errorf("usage: keimling attach <chat>")
		}
		t, err := client.resolve(ctx, rest[0])
		if err != nil {
			return true, err
		}
		_ = errOut
		return true, runRemoteCLIThread(client.base, client.secret, t.ID)
	}
	return false, nil
}

func str(v any) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

func verbLs(ctx context.Context, c *verbClient, out io.Writer, asJSON bool) error {
	threads, err := c.threads(ctx)
	if err != nil {
		return err
	}
	approvals, _ := c.approvals(ctx)
	waiting := map[string]int{}
	for _, a := range approvals {
		waiting[str(a["thread_id"])]++
	}
	rows := make([]map[string]any, 0, len(threads))
	for _, t := range threads {
		s, err := c.session(ctx, t.ID)
		if err != nil {
			return err
		}
		row := map[string]any{
			"chat":    t.ID,
			"title":   t.Title,
			"state":   str(s["state"]),
			"needs":   waiting[t.ID],
			"running": s["busy"] == true,
		}
		rows = append(rows, row)
	}
	if asJSON {
		b, _ := json.MarshalIndent(rows, "", "  ")
		fmt.Fprintln(out, string(b))
		return nil
	}
	fmt.Fprintf(out, "%-14s %-28s %-8s %s\n", "CHAT", "TITLE", "STATE", "NEEDS")
	for _, r := range rows {
		needs := "—"
		if n, _ := r["needs"].(int); n > 0 {
			needs = strconv.Itoa(n) + " waiting"
		}
		fmt.Fprintf(out, "%-14s %-28.28s %-8s %s\n", str(r["chat"]), str(r["title"]), str(r["state"]), needs)
	}
	return nil
}

func verbWait(ctx context.Context, c *verbClient, out io.Writer, threadID string, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 30 * time.Minute
	}
	deadline := time.Now().Add(timeout)
	for {
		s, err := c.session(ctx, threadID)
		if err != nil {
			return err
		}
		busy := s["busy"] == true
		var approval any
		if s["approval"] != nil {
			approval = s["approval"]
		}
		if !busy && approval == nil {
			fmt.Fprintf(out, "%s: idle\n", threadID)
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s: still running after %s", threadID, timeout)
		}
		time.Sleep(time.Second)
	}
}

// verbFlags are the options every verb takes.
type verbFlags struct {
	connect string
	secret  string
	json    bool
	deny    bool
	timeout time.Duration
	args    []string
}

func newVerbFlags() *verbFlagSet {
	return &verbFlagSet{f: &verbFlags{}}
}

type verbFlagSet struct {
	f *verbFlags
}

func (v *verbFlagSet) Parse(args []string) error {
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "--" {
			i++
			break
		}
		if !strings.HasPrefix(a, "-") {
			// Flags may follow the words, so "send abc hello --connect …" works.
			v.f.args = append(v.f.args, a)
			i++
			continue
		}
		name, val, hasVal := strings.Cut(strings.TrimLeft(a, "-"), "=")
		take := func() (string, error) {
			if hasVal {
				return val, nil
			}
			if i+1 >= len(args) {
				return "", fmt.Errorf("%s needs a value", name)
			}
			i++
			return args[i], nil
		}
		switch name {
		case "connect":
			s, err := take()
			if err != nil {
				return err
			}
			v.f.connect = s
		case "access-secret", "secret":
			s, err := take()
			if err != nil {
				return err
			}
			v.f.secret = s
		case "json":
			v.f.json = true
		case "deny":
			v.f.deny = true
		case "timeout":
			s, err := take()
			if err != nil {
				return err
			}
			if d, err := time.ParseDuration(s); err == nil {
				v.f.timeout = d
			} else if n, err := strconv.Atoi(s); err == nil {
				v.f.timeout = time.Duration(n) * time.Second
			} else {
				return fmt.Errorf("--timeout %q: use seconds or a duration", s)
			}
		case "help", "h":
			return fmt.Errorf("usage: keimling %s", strings.Join(os.Args[1:], " "))
		default:
			return fmt.Errorf("unknown flag %q", a)
		}
		i++
	}
	v.f.args = append(v.f.args, args[i:]...)
	return nil
}

func (v *verbFlagSet) Args() []string { return v.f.args }
