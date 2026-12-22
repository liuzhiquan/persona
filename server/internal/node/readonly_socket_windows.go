//go:build windows

package node

import (
	"github.com/nwverse/persona/server/internal/node/secgate/readonlyreport"
	"golang.org/x/sys/windows"
)

func allowReadonlyCodexSocket(path, codexHome string) error {
	return readonlyreport.AllowReadonlyCodexSocket(path, codexHome)
}

func readonlyCodexSID(home string) (*windows.SID, error) {
	return readonlyreport.CodexSID(home)
}

func grantReadonlySocketData(path string, capability, group *windows.SID) error {
	return readonlyreport.GrantReadonlySocketData(path, capability, group)
}
