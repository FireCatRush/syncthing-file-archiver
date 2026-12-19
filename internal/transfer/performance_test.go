package transfer

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func BenchmarkRetainedScan(b *testing.B) {
	dir := b.TempDir()
	drop := filepath.Join(dir, "Drop")
	if err := os.Mkdir(drop, 0700); err != nil {
		b.Fatal(err)
	}
	if err := PrepareDrop(drop, "bench", true); err != nil {
		b.Fatal(err)
	}
	q, err := NewChannel(filepath.Join(dir, "channel"), nil)
	if err != nil {
		b.Fatal(err)
	}
	sender, err := q.NewSender(drop, "", "bench")
	if err != nil {
		b.Fatal(err)
	}
	defer sender.Close()
	const files = 128
	old := time.Now().Add(-time.Minute)
	for i := range files {
		path := filepath.Join(drop, fmt.Sprintf("data-%04d.dat", i))
		if err = os.WriteFile(path, []byte("completed"), 0600); err != nil {
			b.Fatal(err)
		}
		if err = os.Chtimes(path, old, old); err != nil {
			b.Fatal(err)
		}
	}
	ctx := context.Background()
	sender.Reconcile(ctx)
	if n, _ := sender.Reconcile(ctx); n != files {
		b.Fatal(n)
	}
	for i := range files {
		key := requestKey(fmt.Sprintf("data-%04d.dat", i))
		_, id, err := q.readRequest(key)
		if err != nil {
			b.Fatal(err)
		}
		if err = os.WriteFile(q.receiptPath(key), []byte(id+"\n"), 0600); err != nil {
			b.Fatal(err)
		}
	}
	if n, again := sender.Reconcile(ctx); n != 0 || again {
		b.Fatal(n, again)
	}
	b.ReportAllocs()
	for b.Loop() {
		if n, again := sender.Reconcile(ctx); n != 0 || again {
			b.Fatal(n, again)
		}
	}
}

func BenchmarkFileHash(b *testing.B) {
	data := make([]byte, 1<<20)
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := digest(context.Background(), io.LimitReader(bytes.NewReader(data), int64(len(data)))); err != nil {
			b.Fatal(err)
		}
	}
}
