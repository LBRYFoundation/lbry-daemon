package rpc

import (
	"net/http"
	"sort"
	"time"

	"lbry/daemon/blob"
)

// blobStat is what a blob manager may offer besides the interface: the size and age of a blob without reading it.
type blobStat interface {
	Stat(blobHash string) (size int64, stored time.Time, ok bool)
}

// megabyte is the unit of the storage limits, as in lbry-sdk.
const megabyte = 1 << 20

// blobsOverLimit are the blobs to delete so that what is kept fits in limitMB megabytes: the oldest first, and by
// hash where the age is not known. A limit of 0 is no limit, and nothing is deleted.
func blobsOverLimit(manager blob.BlobManager, limitMB int64) []string {
	if limitMB <= 0 {
		return nil
	}
	type stored struct {
		hash string
		size int64
		at   time.Time
	}
	stat, canStat := manager.(blobStat)
	var blobs []stored
	var used int64
	for _, blobHash := range manager.List() {
		one := stored{hash: blobHash}
		if canStat {
			size, at, ok := stat.Stat(blobHash)
			if !ok {
				continue
			}
			one.size, one.at = size, at
		} else {
			one.size = int64(len(manager.Get(blobHash)))
		}
		used += one.size
		blobs = append(blobs, one)
	}
	over := used - limitMB*megabyte
	if over <= 0 {
		return nil
	}
	sort.Slice(blobs, func(i, j int) bool {
		if !blobs[i].at.Equal(blobs[j].at) {
			return blobs[i].at.Before(blobs[j].at)
		}
		return blobs[i].hash < blobs[j].hash
	})
	var remove []string
	for _, one := range blobs {
		if over <= 0 {
			break
		}
		remove = append(remove, one.hash)
		over -= one.size
	}
	return remove
}

// blob_clean makes room: it deletes the oldest blobs until what is kept fits in the blob_storage_limit setting,
// which is in megabytes. With no limit (0, the default) it deletes nothing, as in lbry-sdk. It does not empty
// the blob manager: the desktop app calls it every time a hosting setting is saved.
func handleJSONRPCMessageBlobClean(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	_, authenticated := rpcServer.authManager.ValidateAdminUser(req)
	if !authenticated {
		handleUnauthorized(w)
		return
	}
	if rpcServer.blobManager == nil {
		sendErrorResponse(w, 500, "Blob Manager component is not running.")
		return
	}
	var limit int64
	switch value := rpcServer.configuration.Get("blob_storage_limit").(type) {
	case int:
		limit = int64(value)
	case int64:
		limit = value
	case float64:
		limit = int64(value)
	}
	ok := true
	for _, blobHash := range blobsOverLimit(rpcServer.blobManager, limit) {
		if err := rpcServer.blobManager.Delete(blobHash); err != nil {
			ok = false
		}
	}
	sendResultResponse(w, ok)
}
