//go:build !darwin

package platform

import "errors"

// ProxyCommandPlan is implemented on macOS where unprivileged desktop apps
// execute the Go-computed `networksetup` commands inside a sudo batch.
type ProxyCommandPlan struct {
	HasOwner bool           `json:"has_owner"`
	Commands [][]string     `json:"commands"`
	Snapshot *ProxySnapshot `json:"snapshot,omitempty"`
}

func PlanSetSystemProxy(int) (*ProxyCommandPlan, error) {
	return nil, errors.New("platform: proxy command planning is only used on macOS")
}

func PlanRestoreSystemProxy() (*ProxyCommandPlan, error) {
	return &ProxyCommandPlan{HasOwner: false}, nil
}

func HasDarwinProxyOwner() bool { return false }

func ClearDarwinProxyOwner() {}
