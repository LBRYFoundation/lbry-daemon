package rpc

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"slices"
	"sort"
	"strings"

	"lbry/daemon/auth"
	"lbry/daemon/blob"
	"lbry/daemon/reflector"
	"lbry/daemon/stream"
	"lbry/daemon/wallet"
)

// A file, to this daemon, is a stream whose descriptor is in the blob manager: one it published, or one whose
// blobs it was sent. It keeps no table of downloads as lbry-sdk does, and saves no copy in a download folder,
// so what lbry-sdk says about that copy (file_name, download_path) is null here.

// fileControls are the parameters of the file commands that are not filters.
var fileControls = []string{"page", "page_size", "sort", "reverse", "comparison", "wallet_id", "full_status",
	"delete_from_download_dir", "delete_all", "status", "reflector"}

// fileOf is a stream as lbry-sdk's file object. claim is the wallet's claim that publishes it, or nil.
func fileOf(stored *stream.Stored, claim map[string]any) map[string]any {
	lower, upper := stored.Size()
	status := "stopped"
	if stored.Complete() {
		status = "finished"
	}
	item := map[string]any{
		"streaming_url":           "http://localhost:5280/stream/" + stored.SDHash,
		"completed":               stored.Complete(),
		"file_name":               nil,
		"download_directory":      nil,
		"download_path":           nil,
		"points_paid":             0.0,
		"stopped":                 true,
		"stream_hash":             stored.Descriptor.StreamHash,
		"stream_name":             stored.Name(),
		"suggested_file_name":     stored.SuggestedFileName(),
		"sd_hash":                 stored.SDHash,
		"mime_type":               stored.MIMEType(),
		"key":                     stored.Descriptor.Key,
		"total_bytes_lower_bound": lower,
		"total_bytes":             upper,
		"written_bytes":           0,
		"blobs_completed":         stored.Have,
		"blobs_in_stream":         len(stored.Blobs),
		"blobs_remaining":         len(stored.Blobs) - stored.Have,
		"status":                  status,
		"claim_id":                nil,
		"txid":                    nil,
		"nout":                    nil,
		"outpoint":                nil,
		"metadata":                nil,
		"channel_claim_id":        nil,
		"channel_name":            nil,
		"claim_name":              nil,
		"content_fee":             nil,
		"purchase_receipt":        nil,
		"added_on":                nil,
		"height":                  nil,
		"confirmations":           nil,
		"timestamp":               nil,
		"is_fully_reflected":      false,
		"reflector_progress":      0,
		"uploading_to_reflector":  false,
	}
	if stored.AddedOn != 0 {
		item["added_on"] = stored.AddedOn
	}
	if claim != nil {
		item["claim_id"] = claim["claim_id"]
		item["claim_name"] = claim["name"]
		item["txid"] = claim["txid"]
		item["nout"] = claim["nout"]
		item["outpoint"] = fmt.Sprintf("%v:%v", claim["txid"], claim["nout"])
		item["metadata"] = claim["value"]
		item["height"] = claim["height"]
		item["confirmations"] = claim["confirmations"]
		item["timestamp"] = claim["timestamp"]
		if channel, signed := claim["signing_channel"].(map[string]any); signed {
			item["channel_claim_id"] = channel["claim_id"]
			item["channel_name"] = channel["name"]
		}
	}
	return item
}

// file is a stream with its file object.
type file struct {
	stored *stream.Stored
	item   map[string]any
}

// claimsBySDHash are the stream claims of the wallet, by the hash of the stream descriptor they publish. It is
// empty when there is no wallet or the wallet server does not answer: a file is still a file without its claim.
func claimsBySDHash(rpcServer *RPCServer, user *auth.User, walletID string) map[string]map[string]any {
	claims := map[string]map[string]any{}
	walletObj := rpcServer.walletManager.Read(user, walletID)
	if walletObj == nil {
		return claims
	}
	owned, err := ownedClaims(rpcServer.hub, walletObj.Accounts, nil, nil, []string{"stream"})
	if err != nil {
		return claims
	}
	for _, claim := range owned {
		value, _ := claim.item["value"].(map[string]any)
		source, _ := value["source"].(map[string]any)
		if sdHash, has := source["sd_hash"].(string); has && sdHash != "" {
			claims[sdHash] = claim.item
		}
	}
	return claims
}

// filesOf are the files of the blob manager that pass the filters of the request: every parameter that is not
// a control is a field of the file object that must match. It answers the error itself.
func filesOf(rpcServer *RPCServer, w http.ResponseWriter, user *auth.User, paramsMap map[string]any) ([]file, bool) {
	walletID, err := GetStringParameter(paramsMap, "wallet_id", false, wallet.DEFAULT_WALLET)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return nil, false
	}
	comparison, err := GetStringParameter(paramsMap, "comparison", false, "eq")
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return nil, false
	}
	if !slices.Contains([]string{"eq", "ne", "g", "ge", "l", "le", "in"}, comparison) {
		sendErrorResponse(w, 400, "Parameter 'comparison' must be one of eq, ne, g, ge, l, le or in.")
		return nil, false
	}
	streams := rpcServer.library.Streams()
	claims := map[string]map[string]any{}
	if len(streams) > 0 {
		claims = claimsBySDHash(rpcServer, user, walletID)
	}
	files := make([]file, 0, len(streams))
	for _, stored := range streams {
		files = append(files, file{stored, fileOf(stored, claims[stored.SDHash])})
	}
	for name, wanted := range paramsMap {
		if slices.Contains(fileControls, name) {
			continue
		}
		if len(files) > 0 {
			if _, isField := files[0].item[name]; !isField {
				sendErrorResponse(w, 400, "'"+name+"' is not a field of a file to filter by.")
				return nil, false
			}
		}
		files = slices.DeleteFunc(files, func(candidate file) bool {
			return !fileMatches(candidate.item[name], wanted, comparison)
		})
	}
	return files, true
}

// comparableValue makes the value of a file object and the value of a parameter into things that compare: a number,
// a string or a boolean.
func comparableValue(value any) any {
	switch typed := value.(type) {
	case json.Number:
		if number, err := typed.Float64(); err == nil {
			return number
		}
		return typed.String()
	case int:
		return float64(typed)
	case int64:
		return float64(typed)
	case uint64:
		return float64(typed)
	case uint32:
		return float64(typed)
	case float64, string, bool:
		return typed
	}
	return nil
}

// compareValues orders two values of the same kind: -1, 0 or 1, and whether they could be ordered.
func compareValues(a any, b any) (int, bool) {
	switch left := a.(type) {
	case float64:
		if right, same := b.(float64); same {
			switch {
			case left < right:
				return -1, true
			case left > right:
				return 1, true
			}
			return 0, true
		}
	case string:
		if right, same := b.(string); same {
			return strings.Compare(left, right), true
		}
	case bool:
		if right, same := b.(bool); same {
			switch {
			case left == right:
				return 0, true
			case right:
				return -1, true
			}
			return 1, true
		}
	}
	return 0, false
}

// fileMatches says whether the field of a file passes the filter. A list of wanted values is passed by any of
// them (lbry-sdk's `in`), except with `ne`, which none of them may equal.
func fileMatches(field any, wanted any, comparison string) bool {
	if list, isList := wanted.([]any); isList {
		equal := slices.ContainsFunc(list, func(one any) bool { return fileMatches(field, one, "eq") })
		if comparison == "ne" {
			return !equal
		}
		return equal
	}
	order, ordered := compareValues(comparableValue(field), comparableValue(wanted))
	switch comparison {
	case "ne":
		return !ordered || order != 0
	case "g":
		return ordered && order > 0
	case "ge":
		return ordered && order >= 0
	case "l":
		return ordered && order < 0
	case "le":
		return ordered && order <= 0
	}
	return ordered && order == 0
}

// file_list lists the files: the streams the blob manager has the descriptor of, the one stored last first.
// A parameter that names a field of the file object keeps the files where it matches (`comparison` says how),
// `sort` orders by a field and `reverse` turns the order.
func handleJSONRPCMessageFileList(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	user, authenticated := rpcServer.authManager.ValidateAdminUser(req)
	if !authenticated {
		handleUnauthorized(w)
		return
	}
	paramsMap, ok := params.(map[string]any)
	if !ok {
		paramsMap = map[string]any{}
	}
	page, pageSize, noTotals, ok := pageParameters(w, paramsMap)
	if !ok {
		return
	}
	sortBy, err := GetStringParameter(paramsMap, "sort", false, "")
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	reverse, err := GetBooleanParameter(paramsMap, "reverse", false, false)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	if rpcServer.blobManager == nil {
		sendPage(w, []any{}, page, pageSize, noTotals)
		return
	}
	files, ok := filesOf(rpcServer, w, user, paramsMap)
	if !ok {
		return
	}
	if sortBy != "" && sortBy != "rowid" {
		if len(files) > 0 {
			if _, isField := files[0].item[sortBy]; !isField {
				sendErrorResponse(w, 400, "'"+sortBy+"' is not a field of a file to sort by.")
				return
			}
		}
		sort.SliceStable(files, func(i, j int) bool {
			order, ordered := compareValues(comparableValue(files[i].item[sortBy]), comparableValue(files[j].item[sortBy]))
			return ordered && order < 0
		})
	}
	if reverse {
		slices.Reverse(files)
	}
	items := make([]any, 0, len(files))
	for _, one := range files {
		items = append(items, one.item)
	}
	sendPage(w, items, page, pageSize, noTotals)
}

// fileCommand is the start of the commands that act on files: the admin user, the parameters and the files the
// filters keep. It answers the error itself.
func fileCommand(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) (map[string]any, []file, bool) {
	user, authenticated := rpcServer.authManager.ValidateAdminUser(req)
	if !authenticated {
		handleUnauthorized(w)
		return nil, nil, false
	}
	if rpcServer.blobManager == nil {
		sendErrorResponse(w, 500, "Blob Manager component is not running.")
		return nil, nil, false
	}
	paramsMap, ok := params.(map[string]any)
	if !ok {
		paramsMap = map[string]any{}
	}
	files, ok := filesOf(rpcServer, w, user, paramsMap)
	return paramsMap, files, ok
}

// file_delete removes the blobs of the files the filters keep. Several files are only removed with delete_all,
// as in lbry-sdk; the answer is whether anything was removed. There is no copy in a download folder to remove,
// so delete_from_download_dir changes nothing.
func handleJSONRPCMessageFileDelete(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	paramsMap, files, ok := fileCommand(rpcServer, w, req, params)
	if !ok {
		return
	}
	deleteAll, err := GetBooleanParameter(paramsMap, "delete_all", false, false)
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	if _, err = GetBooleanParameter(paramsMap, "delete_from_download_dir", false, false); err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	if len(files) == 0 || (len(files) > 1 && !deleteAll) {
		sendResultResponse(w, false)
		return
	}
	for _, one := range files {
		rpcServer.library.Delete(one.stored)
	}
	sendResultResponse(w, true)
}

// file_set_status starts or stops the download of a file. This daemon downloads nothing in the background: a
// stream is fetched while it is played. So a file is always stopped, which is what `stop` answers, and `start`
// has nothing to resume: for a file that is whole it says so, and for one with blobs missing it is refused.
func handleJSONRPCMessageFileSetStatus(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	paramsMap, files, ok := fileCommand(rpcServer, w, req, params)
	if !ok {
		return
	}
	status, err := GetStringParameter(paramsMap, "status", true, "")
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	if status != "start" && status != "stop" {
		sendErrorResponse(w, 400, `Status must be "start" or "stop".`)
		return
	}
	if len(files) == 0 {
		sendErrorResponse(w, 400, "Unable to find a file for the filters.")
		return
	}
	switch {
	case status == "stop":
		sendResultResponse(w, "File was already stopped")
	case files[0].stored.Complete():
		sendResultResponse(w, "File is already complete")
	default:
		sendErrorResponse(w, 501, "This daemon does not download a file in the background, so the download cannot be started.")
	}
}

// file_reflect sends the blobs of the files the filters keep to a reflector, and answers the hashes it took.
// `reflector` is its address, host or host:port; without it the default one is used.
func handleJSONRPCMessageFileReflect(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	paramsMap, files, ok := fileCommand(rpcServer, w, req, params)
	if !ok {
		return
	}
	address, err := GetStringParameter(paramsMap, "reflector", false, "")
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	client := reflector.NewReflectorClient(rpcServer.blobManager)
	if address != "" {
		if _, _, err = net.SplitHostPort(address); err != nil {
			address = net.JoinHostPort(address, "5566")
		}
		client.Address = address
	}
	hashes := []string{}
	for _, one := range files {
		hashes = append(hashes, one.stored.SDHash)
		for _, blobHash := range one.stored.Blobs {
			if rpcServer.blobManager.Has(blobHash) {
				hashes = append(hashes, blobHash)
			}
		}
	}
	sendResultResponse(w, client.Reflect(hashes))
}

// blob_list lists blob hashes. Without sd_hash or stream_hash it is every blob the blob manager has; with one
// it is the blobs of that stream, the descriptor first and then the content in order. `needed` keeps the ones
// that are missing and `finished` the ones that are there.
func handleJSONRPCMessageBlobList(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	_, authenticated := rpcServer.authManager.ValidateAdminUser(req)
	if !authenticated {
		handleUnauthorized(w)
		return
	}
	if rpcServer.blobManager == nil {
		sendErrorResponse(w, 500, "Blob Manager component is not running.")
		return
	}
	paramsMap, ok := params.(map[string]any)
	if !ok {
		paramsMap = map[string]any{}
	}
	page, pageSize, noTotals, ok := pageParameters(w, paramsMap)
	if !ok {
		return
	}
	if HasParameter(paramsMap, "uri") {
		sendErrorResponse(w, 501, "Parameter 'uri' is not supported yet: name the stream by sd_hash.")
		return
	}
	sdHash, sdErr := GetStringParameter(paramsMap, "sd_hash", false, "")
	streamHash, streamErr := GetStringParameter(paramsMap, "stream_hash", false, "")
	needed, neededErr := GetBooleanParameter(paramsMap, "needed", false, false)
	finished, finishedErr := GetBooleanParameter(paramsMap, "finished", false, false)
	for _, err := range []error{sdErr, streamErr, neededErr, finishedErr} {
		if err != nil {
			sendErrorResponse(w, 400, err.Error())
			return
		}
	}

	var hashes []string
	if sdHash != "" || streamHash != "" {
		for _, stored := range rpcServer.library.Streams() {
			if (sdHash != "" && stored.SDHash == sdHash) || (sdHash == "" && stored.Descriptor.StreamHash == streamHash) {
				hashes = append([]string{stored.SDHash}, stored.Blobs...)
				break
			}
		}
	} else {
		hashes = rpcServer.blobManager.List()
		sort.Strings(hashes)
	}
	items := []any{}
	for _, blobHash := range hashes {
		has := rpcServer.blobManager.Has(blobHash)
		if (needed && has) || (finished && !has) {
			continue
		}
		items = append(items, blobHash)
	}
	sendPage(w, items, page, pageSize, noTotals)
}

// blob_delete removes a blob. The descriptor of a stream takes the stream with it, as in lbry-sdk. The answer
// is lbry-sdk's message.
func handleJSONRPCMessageBlobDelete(rpcServer *RPCServer, w http.ResponseWriter, req *http.Request, params any) {
	_, authenticated := rpcServer.authManager.ValidateAdminUser(req)
	if !authenticated {
		handleUnauthorized(w)
		return
	}
	if rpcServer.blobManager == nil {
		sendErrorResponse(w, 500, "Blob Manager component is not running.")
		return
	}
	paramsMap, ok := params.(map[string]any)
	if !ok {
		paramsMap = map[string]any{}
	}
	blobHash, err := GetStringParameter(paramsMap, "blob_hash", true, "")
	if err != nil {
		sendErrorResponse(w, 400, err.Error())
		return
	}
	if _, err = blob.DecodeBlobHash(blobHash); err != nil {
		sendResultResponse(w, "Invalid blob hash to delete '"+blobHash+"'")
		return
	}
	for _, stored := range rpcServer.library.Streams() {
		if stored.SDHash == blobHash {
			rpcServer.library.Delete(stored)
			sendResultResponse(w, "Deleted "+blobHash)
			return
		}
	}
	if rpcServer.blobManager.Has(blobHash) {
		_ = rpcServer.blobManager.Delete(blobHash)
	}
	sendResultResponse(w, "Deleted "+blobHash)
}
