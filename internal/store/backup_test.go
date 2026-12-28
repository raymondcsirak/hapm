package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/raymondcsirak/hapm/internal/config"
)

func TestBackupAndRestore(t *testing.T) {
	ctx := t.Context()
	source := open(t, filepath.Join(t.TempDir(), "hapm.db"))
	if err := source.CreateFirstUser(ctx, "me", "correct horse"); err != nil {
		t.Fatal(err)
	}
	session, err := source.Login(ctx, "me", "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := source.SaveDNSCredential(ctx, DNSCredential{Name: "DNS", Provider: "cloudflare", Config: map[string]string{"CF_DNS_API_TOKEN": "token"}}); err != nil {
		t.Fatal(err)
	}
	if err := source.Change(ctx, "me", add("app", "a.test"), applyOK); err != nil {
		t.Fatal(err)
	}
	backup, err := source.Backup(ctx, "backup password")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(backup), "a.test") {
		t.Error("the backup is not encrypted")
	}
	if again, _ := source.Backup(ctx, "backup password"); string(again) == string(backup) {
		t.Error("two backups are the same")
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "hapm.db")
	target := open(t, path)
	checked := errors.New("refused")
	check := func(_ context.Context, s config.State) error {
		if len(s.Hosts) != 1 || s.Hosts[0].Domains[0] != "a.test" {
			t.Errorf("checked %+v", s)
		}
		return checked
	}
	restore := func(data []byte, password string) error {
		return target.PrepareRestore(ctx, data, password, check, "me", "192.0.2.1")
	}
	damaged := append([]byte{}, backup...)
	damaged[len(damaged)/2] ^= 1
	var invalid *InvalidError
	for name, err := range map[string]error{
		"wrong password": restore(backup, "backup passwore"),
		"damaged":        restore(damaged, "backup password"),
		"cut off":        restore(backup[:20], "backup password"),
		"no backup":      restore([]byte(strings.Repeat("x", 1000)), "backup password"),
		"refused":        restore(backup, "backup password"),
	} {
		if !errors.As(err, &invalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if done, err := FinishRestore(dir); done || err != nil {
		t.Fatalf("restored a refused backup: %v", err)
	}
	checked = nil
	if err := restore(backup, "backup password"); err != nil {
		t.Fatal(err)
	}
	if n := len(state(t, target).Hosts); n != 0 {
		t.Error("the database changed too early")
	}
	target.Close()
	oldKey, _ := os.ReadFile(filepath.Join(dir, keyFile))

	// Interrupted after the first file.
	if err := os.WriteFile(path+"-journal", []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	ready := filepath.Join(dir, "restore")
	if err := os.Mkdir(filepath.Join(dir, "aside"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(ready, keyFile), filepath.Join(dir, "aside", keyFile)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(ready, keyFile), 0o700); err != nil { // cannot replace a file
		t.Fatal(err)
	}
	if _, err := FinishRestore(dir); err == nil {
		t.Fatal("not interrupted")
	}
	os.Remove(filepath.Join(ready, keyFile))
	if err := os.Rename(filepath.Join(dir, "aside", keyFile), filepath.Join(ready, keyFile)); err != nil {
		t.Fatal(err)
	}
	if done, err := FinishRestore(dir); !done || err != nil {
		t.Fatalf("not restored: %v", err)
	}
	if done, err := FinishRestore(dir); done || err != nil {
		t.Fatalf("restored twice: %v", err)
	}
	if kept, _ := os.ReadFile(filepath.Join(dir, keyFile+".before-restore")); string(kept) != string(oldKey) {
		t.Error("the old key is not kept")
	}

	target = open(t, path)
	if len(state(t, target).Hosts) != 1 {
		t.Error("the host is missing")
	}
	if _, err := target.Login(ctx, "me", "correct horse"); err != nil {
		t.Errorf("login: %v", err)
	}
	if _, err := target.SessionUser(ctx, session); err == nil {
		t.Error("an old session works")
	}
	if list, err := target.Activities(ctx); err != nil || len(list) != 1 || list[0].Action != "Restore a backup" {
		t.Errorf("activity: %+v, %v", list, err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "restore*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}
