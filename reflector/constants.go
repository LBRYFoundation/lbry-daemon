package reflector

import "time"

const versionClient int = 1
const versionClientLegacy int = 0
const versionServer int = 1
const versionServerLegacy int = 0

const (
	defaultReflectorAddress = "reflector.lbry.com:5566"
	defaultReflectorTimeout = 30 * time.Second
)
