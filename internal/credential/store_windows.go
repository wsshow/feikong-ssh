package credential

import (
	"bytes"
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

func seal(_ string, id string, password []byte) ([]byte, error) {
	return dpapi(password, id, true)
}

func unseal(_ string, id string, data []byte) ([]byte, error) {
	return dpapi(data, id, false)
}

func dpapi(data []byte, id string, encrypt bool) ([]byte, error) {
	if len(data) == 0 || uint64(len(data)) > 1<<32-1 {
		return nil, errors.New("invalid credential size")
	}
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	binding := []byte(id)
	entropy := windows.DataBlob{Size: uint32(len(binding)), Data: &binding[0]}
	var out windows.DataBlob
	var err error
	if encrypt {
		err = windows.CryptProtectData(&in, nil, &entropy, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptUnprotectData(&in, nil, &entropy, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	result := unsafe.Slice(out.Data, out.Size)
	defer clear(result)
	return bytes.Clone(result), nil
}
