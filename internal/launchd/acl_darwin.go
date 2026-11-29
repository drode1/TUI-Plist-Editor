package launchd

import (
	"syscall"
	"unsafe"

	"git.eremezov.ru/e.remezov/tui-plist-editor/internal/locale"
)

// getattrlist(2) reports errors that ls -e may treat as an empty ACL. Only an
// empty ATTR_CMN_EXTENDED_SECURITY value is safe. The fixed attrreference_t
// fits even when the kernel has to truncate the variable-length ACL data.
func checkACL(path string) error {
	const (
		attrBitmapCount         = 5
		attrCMNExtendedSecurity = 0x00400000
		fsoptNoFollow           = 0x0001
		fsoptReportFullSize     = 0x0004
	)
	name, err := syscall.BytePtrFromString(path)
	if err != nil {
		return err
	}
	attrs := struct {
		count, reserved              uint16
		common, vol, dir, file, fork uint32
	}{count: attrBitmapCount, common: attrCMNExtendedSecurity}
	var reply struct {
		size   uint32
		offset int32
		length uint32
	}
	_, _, errno := syscall.Syscall6(syscall.SYS_GETATTRLIST,
		uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&attrs)),
		uintptr(unsafe.Pointer(&reply)), unsafe.Sizeof(reply), fsoptNoFollow|fsoptReportFullSize, 0)
	if errno != 0 {
		return errno
	}
	if reply.length != 0 {
		return locale.Errorf("extended ACL detected", "обнаружен расширенный ACL")
	}
	if reply.size != uint32(unsafe.Sizeof(reply)) || reply.offset != 8 {
		return locale.Errorf("unexpected getattrlist response format", "неожиданный формат ответа getattrlist")
	}
	return nil
}
