package peer

import (
	"bytes"
	"errors"
	"net"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lbry/daemon/blob"
	"lbry/daemon/settings"
)

func TestTheDefaultFixedPeerIsASource(t *testing.T) {
	sources := SourcesFromSetting(settings.InitializeConfiguration().Get("fixed_peers"))
	if !reflect.DeepEqual(sources, []Source{{"cdn.reflector.lbry.com", 5567}}) {
		t.Errorf("sources %v", sources)
	}
	for name, value := range map[string]any{
		"nothing": nil, "not a list": "cdn:5567", "not pairs": []any{"cdn"}, "no port": []any{[]any{"cdn"}},
		"a port that is text": []any{[]any{"cdn", "5567"}}, "no host": []any{[]any{"", 5567}}, "port 0": []any{[]any{"cdn", 0}},
	} {
		if got := SourcesFromSetting(value); len(got) != 0 {
			t.Errorf("%s gave %v", name, got)
		}
	}
}

// testFetcher has an empty blob manager and sources a, b and c, of which those in down give nothing. tried is
// who was asked, in order.
func testFetcher(down map[string]bool, content []byte, tried *[]string) (*Fetcher, blob.BlobManager) {
	manager := blob.NewMemoryBlobManager()
	fetcher := NewFetcher(manager, func() []Source { return []Source{{"a", 1}, {"b", 1}, {"c", 1}} })
	var lock sync.Mutex
	fetcher.download = func(source Source, blobHash string) ([]byte, error) {
		lock.Lock()
		defer lock.Unlock()
		*tried = append(*tried, source.Host)
		if down[source.Host] {
			return nil, errors.New("dead")
		}
		return content, nil
	}
	return fetcher, manager
}

func TestFetcherGivesWhatIsHereWithoutAsking(t *testing.T) {
	var tried []string
	fetcher, manager := testFetcher(nil, []byte("from a peer"), &tried)
	hash := hashOf([]byte("here"))
	manager.Set(hash, []byte("here"))
	if data, ok := fetcher.Fetch(hash); !ok || string(data) != "here" || len(tried) != 0 {
		t.Errorf("%q %v, asked %v", data, ok, tried)
	}
}

func TestFetcherDownloadsKeepsAndRemembersTheSource(t *testing.T) {
	var tried []string
	content := []byte("from a peer")
	down := map[string]bool{"a": true}
	fetcher, manager := testFetcher(down, content, &tried)
	first, second := strings.Repeat("a", 96), strings.Repeat("b", 96)

	if data, ok := fetcher.Fetch(first); !ok || !bytes.Equal(data, content) || !reflect.DeepEqual(tried, []string{"a", "b"}) {
		t.Fatalf("%q %v, asked %v", data, ok, tried)
	}
	if !bytes.Equal(manager.Get(first), content) {
		t.Error("the blob was not kept")
	}
	// It is here now, so nobody is asked again.
	tried = nil
	if _, ok := fetcher.Fetch(first); !ok || len(tried) != 0 {
		t.Errorf("asked %v for a blob that is here", tried)
	}
	// Another blob: the source that answered goes first and the dead one is not asked.
	if _, ok := fetcher.Fetch(second); !ok || !reflect.DeepEqual(tried, []string{"b"}) {
		t.Errorf("asked %v", tried)
	}
	// When that one goes too, the others are asked, the one that failed long ago included once its time is up.
	down["b"] = true
	down["a"] = false
	fetcher.now = func() time.Time { return time.Now().Add(sourceRetryAfter + time.Second) }
	tried = nil
	if _, ok := fetcher.Fetch(strings.Repeat("c", 96)); !ok || !reflect.DeepEqual(tried, []string{"b", "a"}) {
		t.Errorf("asked %v", tried)
	}
}

func TestFetcherFailsWhenNobodyHasTheBlob(t *testing.T) {
	var tried []string
	fetcher, manager := testFetcher(map[string]bool{"a": true, "b": true, "c": true}, nil, &tried)
	hash := strings.Repeat("a", 96)
	if _, err := fetcher.Get(hash); err == nil || strings.Count(err.Error(), "dead") != 3 {
		t.Errorf("error %v", err)
	}
	if _, ok := fetcher.Fetch(hash); ok || manager.Has(hash) {
		t.Error("a blob nobody has was given or kept")
	}
	// No source at all.
	none := NewFetcher(manager, func() []Source { return nil })
	if _, err := none.Get(hash); err == nil || !strings.Contains(err.Error(), "fixed_peers") {
		t.Errorf("without sources: %v", err)
	}
}

func TestFetcherRefusesWhatIsNotABlobHash(t *testing.T) {
	var tried []string
	fetcher, _ := testFetcher(nil, []byte("x"), &tried)
	for _, name := range []string{"", "../wallets/default_wallet", strings.Repeat("A", 96), strings.Repeat("a", 95)} {
		if _, ok := fetcher.Fetch(name); ok || len(tried) != 0 {
			t.Errorf("%q was fetched, asked %v", name, tried)
		}
	}
}

func TestFetcherSharesOneDownloadOfABlob(t *testing.T) {
	manager := blob.NewMemoryBlobManager()
	fetcher := NewFetcher(manager, func() []Source { return []Source{{"a", 1}} })
	var downloads atomic.Int32
	release := make(chan struct{})
	fetcher.download = func(Source, string) ([]byte, error) {
		downloads.Add(1)
		<-release
		return []byte("content"), nil
	}
	hash := strings.Repeat("a", 96)
	var wg sync.WaitGroup
	results := make([]bool, 8)
	for i := range results {
		wg.Go(func() { _, results[i] = fetcher.Fetch(hash) })
	}
	// Let them all get as far as waiting.
	for downloads.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()
	for i, ok := range results {
		if !ok {
			t.Errorf("caller %d did not get the blob", i)
		}
	}
	if got := downloads.Load(); got != 1 {
		t.Errorf("%d downloads of one blob", got)
	}
}

func TestFetcherDownloadsFromAPeerServer(t *testing.T) {
	served := startServer(t)
	host, portText, _ := net.SplitHostPort(served.address)
	port, _ := strconv.Atoi(portText)
	manager := blob.NewMemoryBlobManager()
	fetcher := NewFetcher(manager, func() []Source { return []Source{{host, port}} })

	if data, err := fetcher.Get(served.hash); err != nil || !bytes.Equal(data, served.blob) {
		t.Fatalf("%d bytes, %v", len(data), err)
	}
	if !bytes.Equal(manager.Get(served.hash), served.blob) {
		t.Error("the blob was not kept")
	}
	// A blob the peer does not have.
	if _, err := fetcher.Get(strings.Repeat("a", 96)); err == nil {
		t.Error("a blob the peer does not have was given")
	}
}
