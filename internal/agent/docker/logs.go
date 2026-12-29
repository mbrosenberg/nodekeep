package docker

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

const (
	// maxLineBytes is where long log lines are cut.
	maxLineBytes = 16 << 10
	// maxFrameBytes bounds one frame of the engine's log stream.
	maxFrameBytes = 1 << 20
	// frameHeaderBytes is the size of a frame header: one byte for the stream,
	// three zero bytes, and the big-endian payload length.
	frameHeaderBytes = 8
)

// LogLine is one line of container output.
type LogLine struct {
	Time    time.Time // zero if the engine reported none
	Stderr  bool
	Message string // valid UTF-8 without a line break
}

// readLogs decodes the engine's log stream. Containers with a TTY produce plain
// text; for all others the engine interleaves stdout and stderr in frames.
func readLogs(r io.Reader, yield func(LogLine) error) error {
	reader := bufio.NewReaderSize(r, maxLineBytes)
	header, err := reader.Peek(frameHeaderBytes)
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("read container logs: %w", err)
	}
	// Plain text starts with a timestamp, never with these control bytes.
	if len(header) == frameHeaderBytes && header[0] <= 2 && header[1] == 0 && header[2] == 0 && header[3] == 0 {
		return readFrames(reader, yield)
	}
	return readLines(reader, false, yield)
}

func readFrames(reader io.Reader, yield func(LogLine) error) error {
	// The engine splits a long line over several frames, each with its own
	// timestamp. Only the start of the line is kept.
	var continues [3]bool
	header := make([]byte, frameHeaderBytes)
	lines := bufio.NewReader(nil)
	for {
		if _, err := io.ReadFull(reader, header); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return fmt.Errorf("read log frame: %w", err)
		}
		stream, size := header[0], binary.BigEndian.Uint32(header[4:])
		if stream > 2 || size > maxFrameBytes {
			return errors.New("read log frame: malformed header")
		}
		payload := make([]byte, size)
		if _, err := io.ReadFull(reader, payload); err != nil {
			return fmt.Errorf("read log frame: %w", err)
		}

		text := payload
		if continues[stream] {
			_, text, _ = bytes.Cut(payload, []byte("\n"))
		}
		// A short payload without a line break is the last output of a process
		// that exited, not a split line.
		continues[stream] = len(payload) >= maxLineBytes && !bytes.HasSuffix(payload, []byte("\n"))
		lines.Reset(bytes.NewReader(text))
		if err := readLines(lines, stream == 2, yield); err != nil {
			return err
		}
	}
}

func readLines(reader *bufio.Reader, stderr bool, yield func(LogLine) error) error {
	for {
		line, more, err := reader.ReadLine()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read container logs: %w", err)
		}
		text := string(line)
		for more && err == nil {
			// Read the rest of the line, but keep no more than the limit.
			line, more, err = reader.ReadLine()
			if room := maxLineBytes - len(text); room > 0 {
				text += string(line[:min(room, len(line))])
			}
		}
		if err := yield(parseLine(text, stderr)); err != nil {
			return err
		}
	}
}

func parseLine(text string, stderr bool) LogLine {
	line := LogLine{Stderr: stderr}
	if stamp, message, ok := strings.Cut(text, " "); ok {
		if parsed, err := time.Parse(time.RFC3339Nano, stamp); err == nil {
			line.Time, text = parsed.UTC(), message
		}
	}
	text = strings.TrimRight(text[:min(len(text), maxLineBytes)], "\r")
	line.Message = strings.ToValidUTF8(text, "\uFFFD")
	return line
}
