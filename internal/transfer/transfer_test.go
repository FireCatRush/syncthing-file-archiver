package transfer

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func contents(t *testing.T, name, expected string) {
	t.Helper()
	b, e := os.ReadFile(name)
	must(t, e)
	if string(b) != expected {
		t.Fatalf("unexpected content %q at %s", b, name)
	}
}
func absent(t *testing.T, name string) {
	t.Helper()
	if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s exists (err %v)", name, err)
	}
}

type fixture struct {
	*Sender
	receiver     *Receiver
	src, in, out string
	events       []Event
}

func setup(t *testing.T, cleanup bool) *fixture {
	t.Helper()
	dir := t.TempDir()
	f := &fixture{src: filepath.Join(dir, "Drop"), in: filepath.Join(dir, "in"), out: filepath.Join(dir, "Archive")}
	for _, d := range []string{f.src, f.in, f.out} {
		must(t, os.Mkdir(d, 0700))
	}
	q, e := NewChannel(filepath.Join(dir, "channel"), func(v Event) { f.events = append(f.events, v) })
	must(t, e)
	epoch := ""
	if cleanup {
		epoch = Token()
	}
	must(t, PrepareDrop(f.src, "first", true))
	f.Sender, e = q.NewSender(f.src, epoch, "first")
	must(t, e)
	t.Cleanup(func() { f.Sender.Close() })
	f.receiver, e = q.NewReceiver(f.in, f.out)
	must(t, e)
	t.Cleanup(func() { f.receiver.Close() })
	return f
}
func (f *fixture) issue(t *testing.T, name, body string) (Request, string) {
	t.Helper()
	file := filepath.Join(f.src, name)
	must(t, os.MkdirAll(filepath.Dir(file), 0700))
	must(t, os.WriteFile(file, []byte(body), 0600))
	st, err := os.Stat(file)
	must(t, err)
	_, err = f.process(name, requestKey(name), stamp(st))
	must(t, err)
	h, id, err := f.readRequest(requestKey(name))
	must(t, err)
	return h, id
}
func (f *fixture) archive(t *testing.T, name, body string) {
	t.Helper()
	file := filepath.Join(f.in, name)
	must(t, os.MkdirAll(filepath.Dir(file), 0700))
	must(t, os.WriteFile(file, []byte(body), 0600))
	pending, _ := f.receiver.Reconcile(context.Background())
	if pending != 0 {
		t.Fatalf("archive pending %d: %+v", pending, f.events)
	}
}
func TestPaths(t *testing.T) {
	for _, name := range []string{"../a", "/abs", "a:b", `a\b`, "a//b", "sub/../b", "a/.", "a.", "a ", "abc/\t", "x/NUL.jpg", "com2", "temp.tmp", ".stfolder", "a/.secret/b", "a/xx~"} {
		if _, e := checkName(name); e == nil {
			t.Errorf("unexpected valid path %q", name)
		}
	}
}
func TestNoPayloadCopy(t *testing.T) {
	f := setup(t, false)
	msg := strings.Repeat("payload!", 1024*128)
	h, id := f.issue(t, "测点/abc.csv", msg)
	b, e := os.ReadFile(f.requestPath(requestKey(h.File)))
	must(t, e)
	if len(b) > 1024 || strings.Contains(string(b), "payload!") {
		t.Fatal("payload copied")
	}
	if h.SHA256 != Hash(msg) {
		t.Fatal("hash")
	}
	if pending, _ := f.receiver.Reconcile(context.Background()); pending != 1 {
		t.Fatal("missing data")
	}
	f.archive(t, h.File, msg)
	ok, e := f.complete(h, id)
	must(t, e)
	if !ok {
		t.Fatal("not confirmed")
	}
	contents(t, filepath.Join(f.src, h.File), msg)
	must(t, os.Remove(filepath.Join(f.in, h.File)))
	contents(t, filepath.Join(f.out, h.File), msg)
}
func TestArchiveVersions(t *testing.T) {
	f := setup(t, true)
	for i, body := range []string{"one", "two", "two"} {
		h, id := f.issue(t, "same.csv", body)
		f.archive(t, h.File, body)
		ok, e := f.complete(h, id)
		must(t, e)
		if !ok {
			t.Fatal("unconfirmed", i)
		}
		absent(t, filepath.Join(f.src, h.File))
		f.receiver.pruneReceipts(context.Background())
		absent(t, f.receiptPath(requestKey(h.File)))
		contents(t, filepath.Join(f.out, h.File), "one")
	}
	files, e := os.ReadDir(f.out)
	must(t, e)
	if len(files) != 2 {
		t.Fatal(len(files))
	}
	contents(t, filepath.Join(f.out, "same__"+Hash("two")[:16]+".csv"), "two")
}
func TestCorruptNeverAck(t *testing.T) {
	f := setup(t, true)
	h, id := f.issue(t, "a.bin", "first")
	must(t, os.WriteFile(filepath.Join(f.in, h.File), []byte("wrong"), 0600))
	f.receiver.Reconcile(context.Background())
	if f.confirmed(requestKey(h.File), id) {
		t.Fatal("ACK for bad data")
	}
	absent(t, filepath.Join(f.out, h.File))
	ok, e := f.complete(h, id)
	must(t, e)
	if ok {
		t.Fatal("removed")
	}
	contents(t, filepath.Join(f.src, h.File), "first")
}
func TestNoOldAckOrDifferentPolicy(t *testing.T) {
	for _, cond := range []string{"wrong", "missing", "policy changed", "cleanup disabled", "off when issued", "superseded", "new identity", "writer", "hardlink"} {
		t.Run(cond, func(t *testing.T) {
			f := setup(t, cond != "off when issued")
			h, id := f.issue(t, "sample", "original")
			key := requestKey(h.File)
			path := filepath.Join(f.src, h.File)
			if cond != "missing" {
				f.archive(t, h.File, "original")
			}
			switch cond {
			case "wrong":
				must(t, os.WriteFile(f.receiptPath(key), []byte(Hash("wrong")+"\n"), 0600))
			case "policy changed", "off when issued":
				f.SetEpoch(Token())
			case "cleanup disabled":
				f.SetEpoch("")
			case "superseded":
				// The producer publishes a new file under the same finished path.
				must(t, os.Rename(path, path+".previous"))
				h2, id2 := f.issue(t, h.File, "replaced")
				if h2.Nonce == h.Nonce || id2 == id {
					t.Fatal("reused request")
				}
			case "new identity":
				must(t, os.Rename(path, path+".old"))
				must(t, os.WriteFile(path, []byte("original"), 0600))
			case "writer":
				writer, e := os.OpenFile(path, os.O_WRONLY, 0)
				must(t, e)
				defer writer.Close()
			case "hardlink":
				must(t, os.Link(path, path+".old"))
			}
			_, e := f.complete(h, id)
			if cond != "writer" {
				must(t, e)
			}
			val := "original"
			if cond == "superseded" {
				val = "replaced"
			}
			contents(t, path, val)
		})
	}
}
func TestUnchangedIdentityWithWrongHash(t *testing.T) {
	f := setup(t, true)
	h, _ := f.issue(t, "same", "original")
	h.SHA256 = Hash("replaced")
	id, e := f.writeRequest(h)
	must(t, e)
	f.archive(t, h.File, "replaced")
	_, e = f.complete(h, id)
	must(t, e)
	contents(t, filepath.Join(f.src, h.File), "original")
}

func TestMetadataTamper(t *testing.T) {
	f := setup(t, true)
	h, id := f.issue(t, "a", "value")
	f.archive(t, h.File, "value")
	for _, name := range []string{"../a", "x", "/fixture"} {
		x := h
		x.File = name
		b, e := json.Marshal(x)
		must(t, e)
		must(t, os.WriteFile(f.requestPath(requestKey(h.File)), b, 0600))
		if ok, e := f.complete(h, id); e == nil || ok {
			t.Fatal("invalid request accepted")
		}
		contents(t, filepath.Join(f.src, h.File), "value")
	}
}
func TestClientLifecycle(t *testing.T) {
	f := setup(t, true)
	must(t, PrepareDrop(f.src, "first", false))
	must(t, PrepareDrop(f.src, "first", false))
	for _, name := range []string{"draft.part", "a.tmp", ".secret", "empty"} {
		file := filepath.Join(f.src, name)
		must(t, os.WriteFile(file, nil, 0600))
		old := time.Now().Add(-time.Minute)
		must(t, os.Chtimes(file, old, old))
	}
	ctx := context.Background()
	f.Reconcile(ctx)
	f.Reconcile(ctx)
	list, e := keys(f.Requests, ".json")
	must(t, e)
	if len(list) != 1 || list[0] != requestKey("empty") {
		t.Fatal(list)
	}
	f.archive(t, "empty", "")
	f.Reconcile(ctx)
	absent(t, filepath.Join(f.src, "empty"))
	contents(t, filepath.Join(f.out, "empty"), "")
	must(t, os.WriteFile(filepath.Join(f.src, ".stignore"), []byte("mine"), 0600))
	if PrepareDrop(f.src, "first", false) == nil {
		t.Fatal("existing ignore rules overwritten")
	}
	contents(t, filepath.Join(f.src, ".stignore"), "mine")
}
