package plugins

import (
	"fmt"
	"testing"
	"time"
)

func TestSavedAnswersHaveALimit(t *testing.T) {
	w := newWeb("test", "test", 1, 1, true)
	size := func() (n int) {
		for _, x := range w.saved {
			n += len(x.body)
		}
		return n
	}
	big := make([]byte, 1<<20)
	for i := range 20 {
		w.save(fmt.Sprint(i), big)
		if size() > cacheSize {
			t.Fatalf("%d bytes after %d answers", size(), i+1)
		}
	}
	if _, ok := w.saved["19"]; !ok || len(w.saved) != cacheSize>>20 {
		t.Errorf("the newest answers must stay, but there are %d", len(w.saved))
	}
	w.save("huge", make([]byte, cacheSize))
	if _, ok := w.saved["huge"]; ok || len(w.saved) != cacheSize>>20 {
		t.Error("one answer must not take the place of all others")
	}
	for a, x := range w.saved {
		w.saved[a] = saved{x.body, time.Now().Add(-time.Second)}
	}
	w.save("new", big)
	if len(w.saved) != 1 {
		t.Errorf("%d answers, but all others are outdated", len(w.saved))
	}
}
