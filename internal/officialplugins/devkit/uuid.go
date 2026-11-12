package devkit

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"botsteam/internal/pluginkit"
)

func uuidTool(_ pluginkit.Context, raw json.RawMessage) (any, error) {
	var a struct {
		Version *int `json:"version"`
		Count   *int `json:"count"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	version, err := intArg("version", a.Version, 4, 4, 7)
	if err != nil {
		return nil, err
	}
	if version != 4 && version != 7 {
		return nil, errors.New("version must be 4 or 7")
	}
	count, err := intArg("count", a.Count, 1, 1, 50)
	if err != nil {
		return nil, err
	}
	uuids := make([]string, 0, count)
	for range count {
		var b [16]byte
		if _, err := rand.Read(b[:]); err != nil {
			return nil, errors.New("secure random source unavailable")
		}
		if version == 7 {
			ms := uint64(time.Now().UnixMilli())
			for i := 5; i >= 0; i-- {
				b[i] = byte(ms)
				ms >>= 8
			}
		}
		b[6] = (b[6] & 15) | byte(version<<4)
		b[8] = (b[8] & 63) | 128
		h := hex.EncodeToString(b[:])
		uuids = append(uuids, h[:8]+"-"+h[8:12]+"-"+h[12:16]+"-"+h[16:20]+"-"+h[20:])
	}
	return map[string]any{"uuids": uuids}, nil
}
