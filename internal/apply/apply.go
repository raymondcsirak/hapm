// Package apply is the only code that changes the running HAProxy config.
package apply

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/raymondcsirak/hapm/internal/config"
)

const (
	portsFile = "ports.json" // ports a generation listens on, for preflight
	keep      = 10           // generations left on disk
)

// Pipeline applies states one at a time. Dir holds "generations" and the
// "current" symlink that HAProxy reads.
type Pipeline struct {
	Dir          string
	HAProxy      string // path of the haproxy binary
	MasterSocket string
	StatsSocket  string

	mu     sync.Mutex
	loaded bool // HAProxy is known to run the current generation

	warning atomic.Pointer[string]
	retry   *time.Timer // for old workers with open connections
}

// Init writes and selects a first generation if there is none. It runs before
// HAProxy starts, so it does not reload.
func (p *Pipeline) Init(ctx context.Context, s config.State) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, err := os.Stat(filepath.Join(p.current(), "haproxy.cfg")); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	files, err := config.Render(s, nil)
	if err != nil {
		return err
	}
	name, err := p.write(ctx, files, s.Ports())
	if err != nil {
		return err
	}
	return p.point(name)
}

// Apply makes HAProxy run the state, then calls commit. If any step fails,
// HAProxy and the files go back to what they were and commit has no effect.
func (p *Pipeline) Apply(ctx context.Context, s config.State, commit func() error) error {
	files, err := config.Render(s, unresolved(ctx, s))
	if err != nil {
		return err
	}
	return p.apply(ctx, files, s.Ports(), commit)
}

// Check reports whether HAProxy could run the state here. It changes nothing.
func (p *Pipeline) Check(ctx context.Context, s config.State) error {
	files, err := config.Render(s, unresolved(ctx, s))
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	name, err := p.write(ctx, files, s.Ports())
	if err != nil {
		return err
	}
	return errors.Join(p.preflightNew(s.Ports()), os.RemoveAll(filepath.Join(p.Dir, name)))
}

// preflightNew checks the ports that the current config does not have open.
func (p *Pipeline) preflightNew(ports []int) error {
	open, err := p.currentPorts()
	if err != nil {
		return err
	}
	return preflight(slices.DeleteFunc(slices.Clone(ports), func(port int) bool {
		return slices.Contains(open, port)
	}))
}

// openNew does the same before a change. If a port was in one of the last configs,
// an old worker may still have it: those that did not get the signal to stop keep
// their ports until their last connection is done. They have to go now.
func (p *Pipeline) openNew(ctx context.Context, ports []int) error {
	err := p.preflightNew(ports)
	if err == nil || !p.hadNew(ports) {
		return err
	}
	old, e := p.servingOldWorkers(ctx)
	if e != nil || len(old) == 0 {
		return err
	}
	if e := p.endWorkers(ctx, old, true); e != nil {
		return errors.Join(err, e)
	}
	for end := time.Now().Add(time.Second); err != nil && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond) // they need a moment
		err = p.preflightNew(ports)
	}
	return err
}

// hadNew reports whether an earlier config had one of these ports, and the current
// one has not. The newest generation is the one that is about to go live.
func (p *Pipeline) hadNew(ports []int) bool {
	open, err := p.currentPorts()
	if err != nil {
		return false
	}
	numbers, _ := p.generations()
	for _, n := range numbers[:max(0, len(numbers)-1)] {
		earlier, _ := readPorts(filepath.Join(p.Dir, "generations", strconv.Itoa(n)))
		if slices.ContainsFunc(ports, func(port int) bool { return slices.Contains(earlier, port) && !slices.Contains(open, port) }) {
			return true
		}
	}
	return false
}

func (p *Pipeline) apply(ctx context.Context, files config.Files, ports []int, commit func() error) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	// Once started, finish or undo the change even if the caller goes away.
	ctx = context.WithoutCancel(ctx)

	previous, err := os.Readlink(p.current())
	if err != nil {
		return err
	}
	if p.matches(files) {
		// An earlier process may have stopped between the switch and the reload.
		if !p.loaded {
			if err := p.reload(ctx); err != nil {
				return err
			}
			p.loaded = true
		}
		return commit()
	}
	name, err := p.write(ctx, files, ports)
	if err != nil {
		return err
	}
	discard := func(err error) error {
		return errors.Join(err, os.RemoveAll(filepath.Join(p.Dir, name)))
	}
	if err := p.openNew(ctx, ports); err != nil {
		return discard(err)
	}

	if err := p.point(name); err != nil {
		return discard(err)
	}
	p.loaded = false // until a reload succeeds
	restore := func(err error) error {
		p.loaded = false
		if e := p.point(previous); e != nil {
			return errors.Join(err, fmt.Errorf("cannot restore the previous config: %w", e))
		}
		// Also needed after a failed reload: a lost answer may hide a success.
		if e := p.reload(ctx); e != nil {
			err = errors.Join(err, fmt.Errorf("previous config restored on disk, but: %w", e))
		} else {
			p.loaded = true
		}
		return discard(err)
	}
	if err := p.reload(ctx); err != nil {
		return restore(err)
	}
	p.loaded = true
	if err := commit(); err != nil {
		return restore(fmt.Errorf("cannot save the change: %w", err))
	}
	p.prune()
	return nil
}

func (p *Pipeline) current() string { return filepath.Join(p.Dir, "current") }

func (p *Pipeline) currentPorts() ([]int, error) { return readPorts(p.current()) }

func readPorts(dir string) ([]int, error) {
	data, err := os.ReadFile(filepath.Join(dir, portsFile))
	if err != nil {
		return nil, err
	}
	var ports []int
	return ports, json.Unmarshal(data, &ports)
}

// matches reports whether the current generation already has these files.
func (p *Pipeline) matches(files config.Files) bool {
	for name, want := range files {
		got, err := os.ReadFile(filepath.Join(p.current(), name))
		if err != nil || string(got) != want {
			return false
		}
	}
	return true
}

// write creates and checks a new generation. It returns its path relative to Dir.
func (p *Pipeline) write(ctx context.Context, files config.Files, ports []int) (string, error) {
	numbers, err := p.generations()
	if err != nil {
		return "", err
	}
	next := 1
	if len(numbers) > 0 {
		next = numbers[len(numbers)-1] + 1
	}
	name := filepath.Join("generations", strconv.Itoa(next))
	dir := filepath.Join(p.Dir, name)

	data, err := json.Marshal(ports)
	if err != nil {
		return "", err
	}
	err = writeFile(filepath.Join(dir, portsFile), string(data))
	for file, content := range files {
		err = errors.Join(err, writeFile(filepath.Join(dir, file), content))
	}
	if err == nil {
		err = p.check(ctx, filepath.Join(dir, "haproxy.cfg"))
	}
	if err != nil {
		return "", errors.Join(err, os.RemoveAll(dir))
	}
	return name, nil
}

func writeFile(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(content)
	return errors.Join(err, f.Sync(), f.Close())
}

// point switches the "current" symlink atomically.
func (p *Pipeline) point(name string) error {
	tmp := p.current() + ".tmp"
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Symlink(name, tmp); err != nil {
		return err
	}
	return os.Rename(tmp, p.current())
}

// generations returns the generation numbers on disk in ascending order.
func (p *Pipeline) generations() ([]int, error) {
	entries, err := os.ReadDir(filepath.Join(p.Dir, "generations"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var numbers []int
	for _, e := range entries {
		if n, err := strconv.Atoi(e.Name()); err == nil {
			numbers = append(numbers, n)
		}
	}
	slices.Sort(numbers)
	return numbers, nil
}

// prune removes old generations. The current one is always the newest here.
// Failure only costs disk space, so it is ignored.
func (p *Pipeline) prune() {
	numbers, err := p.generations()
	if err != nil {
		return
	}
	for _, n := range numbers[:max(0, len(numbers)-keep)] {
		os.RemoveAll(filepath.Join(p.Dir, "generations", strconv.Itoa(n)))
	}
}
