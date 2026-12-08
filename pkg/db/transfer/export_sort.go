package transfer

import (
	"bufio"
	"bytes"
	"container/heap"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	defaultExportSortMaxBytes = 8 << 20
	defaultExportSortMaxFanIn = 32
)

type exportSortLimits struct {
	maxBytes int
	maxFanIn int
}

func defaultExportSortLimits() exportSortLimits {
	return exportSortLimits{
		maxBytes: defaultExportSortMaxBytes,
		maxFanIn: defaultExportSortMaxFanIn,
	}
}

func (l exportSortLimits) normalize() exportSortLimits {
	if l.maxBytes <= 0 {
		l.maxBytes = defaultExportSortMaxBytes
	}
	if l.maxFanIn < 2 {
		l.maxFanIn = defaultExportSortMaxFanIn
	}
	return l
}

// exportSorter orders exported records into canonical bundle order while bounding
// both resident memory and open run file descriptors. Small datasets sort in
// memory with no temporary files; larger datasets spill sorted JSONL runs to a
// private temporary directory and perform bounded fan-in k-way merges.
type exportSorter[T any] struct {
	limits exportSortLimits
	cmp    func(a, b T) int
	sizeOf func(T) int

	buf      []T
	bufBytes int
	tmpDir   string
	runs     []string
	nextRun  int
}

func newExportSorter[T any](limits exportSortLimits, cmp func(a, b T) int, sizeOf func(T) int) *exportSorter[T] {
	return &exportSorter[T]{
		limits: limits.normalize(),
		cmp:    cmp,
		sizeOf: sizeOf,
	}
}

func (s *exportSorter[T]) Add(ctx context.Context, item T) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.buf = append(s.buf, item)
	size := s.sizeOf(item)
	if size < 1 {
		size = 1
	}
	s.bufBytes += size
	if s.bufBytes >= s.limits.maxBytes {
		return s.spill()
	}
	return nil
}

func (s *exportSorter[T]) Drain(ctx context.Context, visit func(T) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(s.runs) == 0 {
		slices.SortFunc(s.buf, s.cmp)
		for _, item := range s.buf {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := visit(item); err != nil {
				return err
			}
		}
		s.buf = nil
		s.bufBytes = 0
		return nil
	}
	if len(s.buf) > 0 {
		if err := s.spill(); err != nil {
			return err
		}
	}
	for len(s.runs) > s.limits.maxFanIn {
		batch := s.runs[:s.limits.maxFanIn]
		mergedPath, err := s.mergeToRunFile(ctx, batch)
		if err != nil {
			return err
		}
		for _, path := range batch {
			_ = os.Remove(path)
		}
		s.runs = append(s.runs[s.limits.maxFanIn:], mergedPath)
	}
	return s.mergeRuns(ctx, s.runs, visit)
}

func (s *exportSorter[T]) Close() error {
	s.buf = nil
	s.bufBytes = 0
	s.runs = nil
	if s.tmpDir == "" {
		return nil
	}
	dir := s.tmpDir
	s.tmpDir = ""
	return os.RemoveAll(dir)
}

func (s *exportSorter[T]) ensureTmpDir() error {
	if s.tmpDir != "" {
		return nil
	}
	dir, err := os.MkdirTemp("", "wkdb-export-sort-*")
	if err != nil {
		return fmt.Errorf("create export sort temp dir: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		_ = os.RemoveAll(dir)
		return fmt.Errorf("chmod export sort temp dir: %w", err)
	}
	s.tmpDir = dir
	return nil
}

func (s *exportSorter[T]) createRunFile() (*os.File, string, error) {
	if err := s.ensureTmpDir(); err != nil {
		return nil, "", err
	}
	s.nextRun++
	path := filepath.Join(s.tmpDir, fmt.Sprintf("run-%06d.jsonl", s.nextRun))
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, "", fmt.Errorf("create export sort run file: %w", err)
	}
	return file, path, nil
}

func (s *exportSorter[T]) spill() error {
	if len(s.buf) == 0 {
		return nil
	}
	slices.SortFunc(s.buf, s.cmp)
	file, path, err := s.createRunFile()
	if err != nil {
		return err
	}
	bw := bufio.NewWriterSize(file, 64*1024)
	enc := json.NewEncoder(bw)
	enc.SetEscapeHTML(false)
	for _, item := range s.buf {
		if err := enc.Encode(item); err != nil {
			_ = file.Close()
			_ = os.Remove(path)
			return fmt.Errorf("encode export sort run: %w", err)
		}
	}
	if err := errors.Join(bw.Flush(), file.Close()); err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("flush export sort run: %w", err)
	}
	s.runs = append(s.runs, path)
	s.buf = s.buf[:0]
	s.bufBytes = 0
	return nil
}

func (s *exportSorter[T]) mergeToRunFile(ctx context.Context, paths []string) (string, error) {
	file, outPath, err := s.createRunFile()
	if err != nil {
		return "", err
	}
	bw := bufio.NewWriterSize(file, 64*1024)
	enc := json.NewEncoder(bw)
	enc.SetEscapeHTML(false)
	mergeErr := s.mergeRuns(ctx, paths, func(item T) error {
		return enc.Encode(item)
	})
	closeErr := errors.Join(bw.Flush(), file.Close())
	if mergeErr != nil {
		_ = os.Remove(outPath)
		return "", mergeErr
	}
	if closeErr != nil {
		_ = os.Remove(outPath)
		return "", fmt.Errorf("flush merged export sort run: %w", closeErr)
	}
	return outPath, nil
}

type exportRunCursor[T any] struct {
	file    *os.File
	scanner *bufio.Scanner
	current T
	valid   bool
}

func openExportRunCursor[T any](path string) (*exportRunCursor[T], error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open export sort run: %w", err)
	}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), maxJSONLLineBytes)
	cursor := &exportRunCursor[T]{file: file, scanner: scanner}
	if err := cursor.advance(); err != nil {
		_ = file.Close()
		return nil, err
	}
	return cursor, nil
}

func (c *exportRunCursor[T]) advance() error {
	for c.scanner.Scan() {
		line := bytes.TrimSpace(c.scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var item T
		if err := json.Unmarshal(line, &item); err != nil {
			return fmt.Errorf("decode export sort run: %w", err)
		}
		c.current = item
		c.valid = true
		return nil
	}
	if err := c.scanner.Err(); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("scan export sort run: %w", err)
	}
	c.valid = false
	return nil
}

func (c *exportRunCursor[T]) close() error {
	if c.file == nil {
		return nil
	}
	err := c.file.Close()
	c.file = nil
	return err
}

type exportRunHeap[T any] struct {
	items []*exportRunCursor[T]
	cmp   func(a, b T) int
}

func (h *exportRunHeap[T]) Len() int           { return len(h.items) }
func (h *exportRunHeap[T]) Less(i, j int) bool { return h.cmp(h.items[i].current, h.items[j].current) < 0 }
func (h *exportRunHeap[T]) Swap(i, j int)      { h.items[i], h.items[j] = h.items[j], h.items[i] }
func (h *exportRunHeap[T]) Push(x any)         { h.items = append(h.items, x.(*exportRunCursor[T])) }
func (h *exportRunHeap[T]) Pop() any {
	n := len(h.items)
	item := h.items[n-1]
	h.items[n-1] = nil
	h.items = h.items[:n-1]
	return item
}

func (s *exportSorter[T]) mergeRuns(ctx context.Context, paths []string, visit func(T) error) error {
	cursors := make([]*exportRunCursor[T], 0, len(paths))
	defer func() {
		for _, cursor := range cursors {
			_ = cursor.close()
		}
	}()
	h := &exportRunHeap[T]{cmp: s.cmp}
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		cursor, err := openExportRunCursor[T](path)
		if err != nil {
			return err
		}
		cursors = append(cursors, cursor)
		if cursor.valid {
			h.items = append(h.items, cursor)
		}
	}
	heap.Init(h)
	for h.Len() > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		cursor := heap.Pop(h).(*exportRunCursor[T])
		if err := visit(cursor.current); err != nil {
			return err
		}
		if err := cursor.advance(); err != nil {
			return err
		}
		if cursor.valid {
			heap.Push(h, cursor)
		}
	}
	return nil
}

func compareSubscriberRecord(left, right SubscriberRecord) int {
	return compareSubscriberOrder(
		subscriberOrder{hashSlot: left.HashSlot, channelID: left.ChannelID, channelType: left.ChannelType, uid: left.UID},
		subscriberOrder{hashSlot: right.HashSlot, channelID: right.ChannelID, channelType: right.ChannelType, uid: right.UID},
	)
}

func subscriberRecordApproxBytes(record SubscriberRecord) int {
	return len(record.ChannelID) + len(record.UID) + 64
}

func compareMessageChannelRecord(left, right MessageChannelRecord) int {
	return strings.Compare(left.ChannelKey, right.ChannelKey)
}

func messageChannelRecordApproxBytes(record MessageChannelRecord) int {
	return len(record.ChannelKey) + len(record.ChannelID) + 64
}
