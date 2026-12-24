package reflector

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"lbry/daemon/blob"
	"net"
	"time"
)

type ReflectorClient struct {
	blobManager blob.BlobManager
	Address     string
	Timeout     time.Duration
}

func NewReflectorClient(blobManager blob.BlobManager) *ReflectorClient {
	return &ReflectorClient{
		blobManager: blobManager,
		Address:     defaultReflectorAddress,
		Timeout:     defaultReflectorTimeout,
	}
}

func (reflectorClient *ReflectorClient) address() string {
	if reflectorClient.Address != "" {
		return reflectorClient.Address
	}
	return defaultReflectorAddress
}

func (reflectorClient *ReflectorClient) timeout() time.Duration {
	if reflectorClient.Timeout > 0 {
		return reflectorClient.Timeout
	}
	return defaultReflectorTimeout
}

type reflectorSession struct {
	conn    net.Conn
	decoder *json.Decoder
	timeout time.Duration
}

func (session *reflectorSession) write(data []byte) error {
	if err := session.conn.SetWriteDeadline(time.Now().Add(session.timeout)); err != nil {
		return err
	}
	for len(data) > 0 {
		n, err := session.conn.Write(data)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}

func (session *reflectorSession) read(value any) error {
	if err := session.conn.SetReadDeadline(time.Now().Add(session.timeout)); err != nil {
		return err
	}
	return session.decoder.Decode(value)
}

func (session *reflectorSession) request(request, response any) error {
	data, err := json.Marshal(request)
	if err != nil {
		return err
	}
	if err := session.write(data); err != nil {
		return err
	}
	return session.read(response)
}

func (session *reflectorSession) close() {
	_ = session.conn.Close()
}

func (reflectorClient *ReflectorClient) dial(version int) (*reflectorSession, error) {
	conn, err := net.DialTimeout("tcp", reflectorClient.address(), reflectorClient.timeout())
	if err != nil {
		return nil, err
	}
	session := &reflectorSession{
		conn:    conn,
		decoder: json.NewDecoder(conn),
		timeout: reflectorClient.timeout(),
	}
	requestedVersion := version
	var response VersionResponse
	if err := session.request(VersionRequest{Version: &requestedVersion}, &response); err != nil {
		session.close()
		return nil, fmt.Errorf("reflector handshake: %w", err)
	}
	if response.Version == nil || *response.Version != version {
		session.close()
		got := -1
		if response.Version != nil {
			got = *response.Version
		}
		return nil, fmt.Errorf("reflector handshake: version %d, want %d", got, version)
	}
	return session, nil
}

type streamGroup struct {
	sdHash      string
	sdData      []byte
	descriptor  *blob.StreamDescriptor
	sdRequested bool
	contents    []string
	contentSet  map[string]bool
}

func (group *streamGroup) addContent(hash string) {
	if group.contentSet == nil {
		group.contentSet = map[string]bool{}
	}
	if group.contentSet[hash] {
		return
	}
	group.contentSet[hash] = true
	group.contents = append(group.contents, hash)
}

func (group *streamGroup) wants(hash string) bool {
	return group.contentSet[hash]
}

func descriptorContains(descriptor *blob.StreamDescriptor, hash string) bool {
	for _, info := range descriptor.ContentBlobs() {
		if info.BlobHash == hash {
			return true
		}
	}
	return false
}

func uniqueBlobHashes(blobHashes []string) []string {
	seen := make(map[string]bool, len(blobHashes))
	result := make([]string, 0, len(blobHashes))
	for _, hash := range blobHashes {
		if hash == "" || seen[hash] {
			continue
		}
		seen[hash] = true
		result = append(result, hash)
	}
	return result
}

// buildGroups finds the SD blobs among the requested hashes, or in the blob manager for
// requested content blobs, and groups content hashes with their stream descriptor.
func (reflectorClient *ReflectorClient) buildGroups(requested []string) []*streamGroup {
	groups := []*streamGroup{}
	bySD := map[string]*streamGroup{}
	isSD := map[string]bool{}
	assigned := map[string]bool{}

	for _, hash := range requested {
		if !reflectorClient.blobManager.Has(hash) {
			continue
		}
		data := reflectorClient.blobManager.Get(hash)
		if len(data) == 0 {
			continue
		}
		descriptor, err := blob.ParseDescriptor(data)
		if err != nil {
			continue
		}
		group := &streamGroup{
			sdHash:      hash,
			sdData:      data,
			descriptor:  descriptor,
			sdRequested: true,
			contentSet:  map[string]bool{},
		}
		bySD[hash] = group
		groups = append(groups, group)
		isSD[hash] = true
	}

	for _, hash := range requested {
		if isSD[hash] || assigned[hash] || !reflectorClient.blobManager.Has(hash) {
			continue
		}
		for _, group := range groups {
			if descriptorContains(group.descriptor, hash) {
				group.addContent(hash)
				assigned[hash] = true
				break
			}
		}
	}

	for _, hash := range requested {
		if isSD[hash] || assigned[hash] || !reflectorClient.blobManager.Has(hash) {
			continue
		}
		for _, candidate := range reflectorClient.blobManager.List() {
			if candidate == hash || isSD[candidate] || !reflectorClient.blobManager.Has(candidate) {
				continue
			}
			data := reflectorClient.blobManager.Get(candidate)
			if len(data) == 0 {
				continue
			}
			descriptor, err := blob.ParseDescriptor(data)
			if err != nil || !descriptorContains(descriptor, hash) {
				continue
			}
			group := bySD[candidate]
			if group == nil {
				group = &streamGroup{
					sdHash:     candidate,
					sdData:     data,
					descriptor: descriptor,
					contentSet: map[string]bool{},
				}
				bySD[candidate] = group
				groups = append(groups, group)
				isSD[candidate] = true
			}
			group.addContent(hash)
			assigned[hash] = true
			break
		}
	}

	return groups
}

func (reflectorClient *ReflectorClient) sendBlob(session *reflectorSession, hash string) (bool, error) {
	if !reflectorClient.blobManager.Has(hash) {
		return false, nil
	}
	data := reflectorClient.blobManager.Get(hash)
	if len(data) == 0 || !blob.ValidateBlobHash(data, hash) {
		return false, nil
	}
	size := uint64(len(data))
	var response BlobHashResponse
	if err := session.request(BlobHashRequest{
		BlobHash: &hash,
		BlobSize: &size,
	}, &response); err != nil {
		return false, err
	}
	if response.SendBlob == nil {
		return false, errors.New("reflector: response is missing send_blob")
	}
	if !*response.SendBlob {
		return false, nil
	}
	if err := session.write(data); err != nil {
		return false, err
	}
	var received ReceivedBlobResponse
	if err := session.read(&received); err != nil {
		return false, err
	}
	return received.ReceivedBlob, nil
}

func (reflectorClient *ReflectorClient) reflectGroupV1(session *reflectorSession, group *streamGroup) ([]string, error) {
	sent := []string{}
	size := uint64(len(group.sdData))
	var response SDBlobHashResponse
	if err := session.request(SDBlobHashRequest{
		BlobHash: &group.sdHash,
		BlobSize: &size,
	}, &response); err != nil {
		return sent, err
	}
	if response.SendSDBlob == nil {
		return sent, errors.New("reflector: response is missing send_sd_blob")
	}

	needed := []string{}
	if response.NeededBlobs != nil {
		needed = append(needed, (*response.NeededBlobs)...)
	}
	if *response.SendSDBlob {
		if err := session.write(group.sdData); err != nil {
			return sent, err
		}
		var received ReceivedSDBlobResponse
		if err := session.read(&received); err != nil {
			return sent, err
		}
		if !received.ReceivedSDBlob {
			return sent, nil
		}
		if group.sdRequested {
			sent = append(sent, group.sdHash)
		}
		if len(needed) == 0 {
			needed = append(needed, group.contents...)
		}
	}

	toSend := make([]string, 0, len(needed))
	for _, hash := range needed {
		if !group.wants(hash) || !reflectorClient.blobManager.Has(hash) {
			continue
		}
		duplicate := false
		for _, already := range toSend {
			if already == hash {
				duplicate = true
				break
			}
		}
		if !duplicate {
			toSend = append(toSend, hash)
		}
	}
	for _, hash := range toSend {
		ok, err := reflectorClient.sendBlob(session, hash)
		if err != nil {
			return sent, err
		}
		if ok {
			sent = append(sent, hash)
		}
	}
	return sent, nil
}

func (reflectorClient *ReflectorClient) reflectVersion1(groups []*streamGroup) ([]string, bool) {
	sent := []string{}
	for i, group := range groups {
		session, err := reflectorClient.dial(versionClient)
		if err != nil {
			if i == 0 {
				return sent, true
			}
			return sent, false
		}
		groupSent, err := reflectorClient.reflectGroupV1(session, group)
		session.close()
		sent = append(sent, groupSent...)
		if err != nil {
			return sent, false
		}
	}
	return sent, false
}

func (reflectorClient *ReflectorClient) reflectVersion0(hashes []string) []string {
	sent := []string{}
	if len(hashes) == 0 {
		return sent
	}
	session, err := reflectorClient.dial(versionClientLegacy)
	if err != nil {
		return sent
	}
	defer session.close()
	for _, hash := range hashes {
		ok, err := reflectorClient.sendBlob(session, hash)
		if err != nil {
			break
		}
		if ok {
			sent = append(sent, hash)
		}
	}
	return sent
}

// Reflect uploads the requested blobs to the reflector server. It tries protocol version 1
// (stream descriptor first, then content blobs) and falls back to the legacy version 0 blob
// protocol if version 1 cannot be negotiated. It returns the hashes the server accepted or
// did not already have.
func (reflectorClient *ReflectorClient) Reflect(blobHashes []string) []string {
	requested := uniqueBlobHashes(blobHashes)
	if len(requested) == 0 {
		return []string{}
	}
	groups := reflectorClient.buildGroups(requested)
	if len(groups) > 0 {
		if sent, handshakeFailed := reflectorClient.reflectVersion1(groups); !handshakeFailed {
			return sent
		}
	}
	return reflectorClient.reflectVersion0(requested)
}
