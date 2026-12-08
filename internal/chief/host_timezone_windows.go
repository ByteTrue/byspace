//go:build windows

package chief

import "golang.org/x/sys/windows/registry"

func systemTimezoneCandidates() []string {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\TimeZoneInformation`, registry.QUERY_VALUE)
	if err != nil {
		return nil
	}
	defer key.Close()

	name, _, err := key.GetStringValue("TimeZoneKeyName")
	if err != nil {
		return nil
	}
	if iana := ianaZoneForWindowsKey(name); iana != "" {
		return []string{iana}
	}
	return nil
}
