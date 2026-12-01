package sand

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// boxEvents is `sand box events`: it sends every spooled event, then waits on inotify for new ones,
// and removes an event's file when the Mac acks it. It ends when the Mac hangs up, and an event
// never acked is sent again on the next connection.
func boxEvents(base string, in io.Reader, out io.Writer) error {
	dir := filepath.Join(base, "events")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	fd, err := syscall.InotifyInit1(syscall.IN_CLOEXEC | syscall.IN_NONBLOCK)
	if err != nil {
		return fmt.Errorf("inotify: %w", err)
	}
	// Through an os.File, so a read waits in Go's poller and a Close wakes it.
	watch := os.NewFile(uintptr(fd), "inotify")
	defer watch.Close()
	if _, err := syscall.InotifyAddWatch(fd, dir, syscall.IN_MOVED_TO|syscall.IN_CLOSE_WRITE); err != nil {
		return fmt.Errorf("watching %s: %w", dir, err)
	}
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		acks := bufio.NewScanner(in)
		for acks.Scan() {
			id, ok := strings.CutPrefix(strings.TrimSpace(acks.Text()), "ack ")
			if ok && eventIDRe.MatchString(id) {
				os.Remove(filepath.Join(dir, id+".json"))
			}
		}
	}()
	// A watch event wakes the loop; the Mac hanging up wakes it too, by closing the watch.
	go func() { <-gone; watch.Close() }()

	sent := map[string]bool{}
	buf := make([]byte, 4096)
	for {
		files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
		slices.Sort(files)
		for _, f := range files {
			id := strings.TrimSuffix(filepath.Base(f), ".json")
			if sent[id] {
				continue
			}
			b, err := os.ReadFile(f)
			if err != nil {
				continue
			}
			// The Mac acks the id inside, and an ack removes the file of that name, so a file not
			// named for its id would have another deleted unsent and never be acked itself.
			e, err := ParseEvent(bytes.TrimSpace(b))
			if err == nil && e.ID != id {
				err = fmt.Errorf("its id is %s", e.ID)
			}
			if err != nil {
				fmt.Fprintf(os.Stderr, "sand: dropped %s: %v\n", filepath.Base(f), err)
				os.Remove(f) // not an event; nothing will ever ack it
				continue
			}
			if _, err := fmt.Fprintf(out, "%s\n", bytes.TrimSpace(b)); err != nil {
				return nil // the Mac hung up
			}
			sent[id] = true
		}
		select {
		case <-gone:
			return nil
		default:
		}
		if _, err := watch.Read(buf); err != nil {
			return nil
		}
	}
}
