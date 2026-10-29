package remotessh

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

var receiptMu sync.Mutex

func receiptName(handle, nonce string, epoch uint64) string {
	return digest([]byte(fmt.Sprintf("%d\x00%s\x00%s", epoch, handle, nonce))) + ".json"
}
func (s *helperServer) receiptDir() (string, error) {
	dir := filepath.Join(s.private, "receipts")
	if e := os.Mkdir(dir, 0700); e != nil && !os.IsExist(e) {
		return "", e
	}
	if e := checkPrivate(dir, true); e != nil {
		return "", e
	}
	return dir, nil
}

// Unknown receipts are NEVER pruned to imply cleanup. Exhausting the bound
// blocks further records/runs until explicit administrative reconciliation.
func (s *helperServer) persistReceipt(receipt CleanupReceipt) error {
	receiptMu.Lock()
	defer receiptMu.Unlock()
	dir, e := s.receiptDir()
	if e != nil {
		return e
	}
	entries, e := os.ReadDir(dir)
	if e != nil {
		return e
	}
	if len(entries) >= 1024 {
		type candidate struct {
			name string
			at   int64
		}
		var confirmed []candidate
		for _, entry := range entries {
			if entry.Type().IsRegular() {
				path := filepath.Join(dir, entry.Name())
				if e = checkPrivate(path, false); e != nil {
					continue
				}
				b, e := os.ReadFile(path)
				if e != nil || len(b) > 8192 {
					continue
				}
				var r CleanupReceipt
				if json.Unmarshal(b, &r) == nil && r.Cleanup == "confirmed" {
					confirmed = append(confirmed, candidate{entry.Name(), r.At.UnixNano()})
				}
			}
		}
		if len(confirmed) == 0 {
			return errors.New("cleanup receipt bound exhausted by unknown records")
		}
		sort.Slice(confirmed, func(i, j int) bool { return confirmed[i].at < confirmed[j].at })
		if e = os.Remove(filepath.Join(dir, confirmed[0].name)); e != nil {
			return e
		}
	}
	b, e := json.Marshal(receipt)
	if e != nil {
		return e
	}
	if len(b) > 8192 {
		return errors.New("receipt exceeds bound")
	}
	return atomicPrivateWrite(filepath.Join(dir, receiptName(receipt.RunHandle, receipt.RunNonce, receipt.Epoch)), b)
}
func (s *helperServer) readReceipt(handle, nonce string, epoch uint64) (CleanupReceipt, error) {
	var r CleanupReceipt
	if handle == "" || nonce == "" || len(handle) > 128 || len(nonce) > 128 {
		return r, ErrCleanupUnknown
	}
	receiptMu.Lock()
	defer receiptMu.Unlock()
	dir, e := s.receiptDir()
	if e != nil {
		return r, ErrCleanupUnknown
	}
	p := filepath.Join(dir, receiptName(handle, nonce, epoch))
	if e = checkPrivate(p, false); e != nil {
		return r, ErrCleanupUnknown
	}
	st, e := os.Stat(p)
	if e != nil || st.Size() > 8192 {
		return r, ErrCleanupUnknown
	}
	b, e := os.ReadFile(p)
	if e != nil {
		return r, ErrCleanupUnknown
	}
	if e = json.Unmarshal(b, &r); e != nil {
		return r, ErrCleanupUnknown
	}
	if r.RunHandle != handle || r.RunNonce != nonce || r.Epoch != epoch {
		return CleanupReceipt{}, ErrCleanupUnknown
	}
	return r, nil
}
