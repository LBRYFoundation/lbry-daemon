package blob

import (
	"fmt"
	"sync"
	"testing"
)

func TestManagerSetAndGetStoredBlob(t *testing.T) {
	var manager BlobManager // the zero value works, as the RPC tests use it
	if err := manager.Set("abc", []byte("data"), false); err != nil {
		t.Fatal(err)
	}
	data, ok := manager.Get("abc")
	if !ok || string(data) != "data" {
		t.Fatalf("got %q, %v", data, ok)
	}
}

// Servers share one manager, so reads and writes at once must be safe (run with -race).
func TestManagerIsSafeForConcurrentUse(t *testing.T) {
	manager := &BlobManager{}
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			hash := fmt.Sprintf("blob%d", i%5)
			_ = manager.Set(hash, []byte{byte(i)}, i%2 == 0)
			manager.Get(hash)
		}()
	}
	wg.Wait()
}

func TestGuessMIMEFromHexName(t *testing.T) {
	sd := &StreamDescriptor{SuggestedFileName: "6d6f7669652e6d7034"} // movie.mp4
	if got := sd.MIMEType(); got != "video/mp4" {
		t.Errorf("MIMEType = %q", got)
	}
}
