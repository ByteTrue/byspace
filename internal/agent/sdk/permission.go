package sdk

import "reflect"

// SamePermission compares the identity of immutable pending cards. An adapter
// publishes the same card until settlement and allocates a new one on reuse,
// even if the provider sends byte-for-byte identical input. Both maps remain
// referenced throughout the comparison. No pointer crosses a wire boundary.
func SamePermission(a, b map[string]any) bool {
	return a != nil && b != nil && reflect.ValueOf(a).Pointer() == reflect.ValueOf(b).Pointer()
}
