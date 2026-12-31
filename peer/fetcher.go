package peer

import (
	"errors"
	"fmt"
	"lbry/daemon/blob"
	"net"
	"strconv"
	"sync"
	"time"
)

// sourceRetryAfter is how long a source that did not give a blob it was asked for is left until last, so that a
// dead one costs its timeout once and not for every blob of a stream.
const sourceRetryAfter = 5 * time.Minute

// Source is a peer that is asked for blobs, by name: an entry of the fixed_peers setting.
type Source struct {
	Host string
	Port int
}

func (source Source) String() string { return net.JoinHostPort(source.Host, strconv.Itoa(source.Port)) }

// SourcesFromSetting reads a list of servers as the settings give it: [host, port] pairs.
func SourcesFromSetting(value any) []Source {
	list, _ := value.([]any)
	sources := []Source{}
	for _, entry := range list {
		pair, ok := entry.([]any)
		if !ok || len(pair) != 2 {
			continue
		}
		host, hostOk := pair[0].(string)
		port, portOk := pair[1].(int)
		if hostOk && portOk && host != "" && port > 0 {
			sources = append(sources, Source{host, port})
		}
	}
	return sources
}

// Fetcher gets a blob from the blob manager, and one that is not there from the sources, which are asked in turn.
// What it downloads is kept in the blob manager, so it is downloaded once and can be given to other peers.
type Fetcher struct {
	blobManager blob.BlobManager
	// sources is read for every blob that has to be downloaded, so a change of the setting applies at once.
	sources  func() []Source
	download func(source Source, blobHash string) ([]byte, error)
	now      func() time.Time

	mutex    sync.Mutex
	last     string               // the source that gave a blob last
	failed   map[string]time.Time // sources that did not, and when
	inFlight map[string]*fetch    // blobs being downloaded now
}

// fetch is a download that others asking for the same blob wait for.
type fetch struct {
	done chan struct{}
	data []byte
	err  error
}

func NewFetcher(blobManager blob.BlobManager, sources func() []Source) *Fetcher {
	return &Fetcher{
		blobManager: blobManager,
		sources:     sources,
		download:    downloadFromSource,
		now:         time.Now,
		failed:      map[string]time.Time{},
		inFlight:    map[string]*fetch{},
	}
}

// downloadFromSource looks the source up and asks its addresses in turn: a name like cdn.reflector.lbry.com is
// several servers, and one of them being down should not cost the blob.
func downloadFromSource(source Source, blobHash string) ([]byte, error) {
	addresses, err := net.LookupIP(source.Host)
	if err != nil {
		return nil, err
	}
	if len(addresses) == 0 {
		return nil, errors.New("no address for " + source.Host)
	}
	errs := []error{}
	for _, address := range addresses {
		data, err := DownloadBlob(address, source.Port, blobHash)
		if err == nil {
			return data, nil
		}
		errs = append(errs, err)
	}
	return nil, errors.Join(errs...)
}

// Fetch returns the blob, and whether it could be had. It is what the stream server reads blobs with.
func (fetcher *Fetcher) Fetch(blobHash string) ([]byte, bool) {
	data, err := fetcher.Get(blobHash)
	if err != nil {
		fmt.Println("Blob", blobHash[:min(len(blobHash), 12)], "could not be retrieved:", err)
		return nil, false
	}
	return data, true
}

// Get returns the blob: the one of the blob manager, or one downloaded from a source and checked against its
// hash. Several callers asking for the same blob share one download.
func (fetcher *Fetcher) Get(blobHash string) ([]byte, error) {
	// The hash may come from a request, and names a file in the blob manager.
	if _, err := blob.DecodeBlobHash(blobHash); err != nil {
		return nil, err
	}
	if fetcher.blobManager.Has(blobHash) {
		if data := fetcher.blobManager.Get(blobHash); data != nil {
			return data, nil
		}
	}

	fetcher.mutex.Lock()
	if running, has := fetcher.inFlight[blobHash]; has {
		fetcher.mutex.Unlock()
		<-running.done
		return running.data, running.err
	}
	running := &fetch{done: make(chan struct{})}
	fetcher.inFlight[blobHash] = running
	fetcher.mutex.Unlock()

	running.data, running.err = fetcher.fromSources(blobHash)
	if running.err == nil {
		if err := fetcher.blobManager.Set(blobHash, running.data); err != nil {
			fmt.Println("Blob", blobHash[:12], "was downloaded but could not be kept:", err)
		}
	}
	fetcher.mutex.Lock()
	delete(fetcher.inFlight, blobHash)
	fetcher.mutex.Unlock()
	close(running.done)
	return running.data, running.err
}

// order puts the source that gave a blob last first, then the others as the setting has them, and those that
// failed lately at the end.
func (fetcher *Fetcher) order(sources []Source) []Source {
	fetcher.mutex.Lock()
	defer fetcher.mutex.Unlock()
	var first, good, bad []Source
	for _, source := range sources {
		key := source.String()
		failedAt, failed := fetcher.failed[key]
		switch {
		case key == fetcher.last:
			first = append(first, source)
		case failed && fetcher.now().Sub(failedAt) < sourceRetryAfter:
			bad = append(bad, source)
		default:
			good = append(good, source)
		}
	}
	return append(append(first, good...), bad...)
}

func (fetcher *Fetcher) fromSources(blobHash string) ([]byte, error) {
	sources := fetcher.order(fetcher.sources())
	if len(sources) == 0 {
		return nil, errors.New("the blob is not here and no peer is set in fixed_peers")
	}
	errs := []error{}
	for _, source := range sources {
		data, err := fetcher.download(source, blobHash)
		key := source.String()
		fetcher.mutex.Lock()
		if err == nil {
			fetcher.last = key
			delete(fetcher.failed, key)
			fetcher.mutex.Unlock()
			return data, nil
		}
		fetcher.failed[key] = fetcher.now()
		if fetcher.last == key {
			fetcher.last = ""
		}
		fetcher.mutex.Unlock()
		errs = append(errs, fmt.Errorf("%s: %w", key, err))
	}
	return nil, errors.Join(errs...)
}
