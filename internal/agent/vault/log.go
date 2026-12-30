package vault

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"
)

// Read is one request of an app to OpenBao.
type Read struct {
	Time         time.Time
	App          string
	Action, Path string
	Address      string
	Refused      bool
}

// ScanLog calls yield for each request of an app in a part of the log of OpenBao, the oldest
// first. The part is at most size bytes long, and at the end of the file.
func ScanLog(name string, size int64, yield func(Read)) error {
	file, err := os.Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	start := max(0, info.Size()-size)
	lines := bufio.NewScanner(io.NewSectionReader(file, start, info.Size()-start))
	lines.Buffer(nil, 1<<20)
	if start > 0 {
		lines.Scan() // the rest of a line
	}
	for lines.Scan() {
		if read, ok := parseRead(lines.Bytes()); ok {
			yield(read)
		}
	}
	return lines.Err()
}

func parseRead(line []byte) (Read, bool) {
	// Most lines are about Nodekeep. This is much faster than decoding all of them.
	if !bytes.Contains(line, []byte(`"type":"response"`)) || !bytes.Contains(line, []byte(`"role_name":"`+rolePrefix)) || bytes.Contains(line, []byte(`"role_name":"`+agentPrefix)) {
		return Read{}, false
	}
	var entry struct {
		Time time.Time
		Auth struct {
			Metadata struct {
				Role string `json:"role_name"`
			}
		}
		Request struct {
			Operation, Path string
			Address         string `json:"remote_address"`
		}
		Error string
	}
	if json.Unmarshal(line, &entry) != nil {
		return Read{}, false
	}
	path, ok := strings.CutPrefix(entry.Request.Path, DataPath(""))
	if !ok {
		if path, ok = strings.CutPrefix(entry.Request.Path, mount+"/metadata/"); !ok && entry.Error == "" {
			return Read{}, false // Its sign-in, for example.
		}
	}
	app, _, _ := strings.Cut(strings.TrimPrefix(entry.Auth.Metadata.Role, rolePrefix), ".")
	read := Read{Time: entry.Time, App: app, Action: "read", Path: path, Address: entry.Request.Address, Refused: entry.Error != ""}
	if entry.Request.Operation != "read" && entry.Request.Operation != "list" {
		read.Action = "changed"
	}
	return read, true
}
