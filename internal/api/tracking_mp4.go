package api

import (
	"encoding/binary"
	"errors"
	"io"
	"sort"
)

type mp4PlaybackTimeline struct {
	FrameTimes []float64 `json:"frameTimes"`
	Duration   float64   `json:"duration"`
}

// Read the presentation timestamps from a complete, nonfragmented MP4. This
// reads its index without decoding or scanning the compressed video frames.
func readMP4PlaybackTimeline(input io.ReaderAt, size int64) *mp4PlaybackTimeline {
	movie := mp4Child(io.NewSectionReader(input, 0, size), "moov")
	if movie == nil || mp4Child(movie, "mvex") != nil {
		return nil
	}
	movieScale := mp4Timescale(mp4Child(movie, "mvhd"))
	_, _ = movie.Seek(0, io.SeekStart)
	for {
		kind, track, err := nextMP4Box(movie)
		if err != nil {
			return nil
		}
		if kind != "trak" {
			continue
		}
		handler := mp4Child(track, "mdia", "hdlr")
		var medium [4]byte
		if handler == nil {
			continue
		}
		if _, err := handler.ReadAt(medium[:], 8); err != nil || string(medium[:]) != "vide" {
			continue
		}
		return mp4TrackFrameTimes(track, movieScale)
	}
}

func mp4TrackFrameTimes(track *io.SectionReader, movieScale uint32) *mp4PlaybackTimeline {
	scale := mp4Timescale(mp4Child(track, "mdia", "mdhd"))
	samples := mp4Child(track, "mdia", "minf", "stbl")
	if scale == 0 || samples == nil {
		return nil
	}
	descriptions := mp4Child(samples, "stsd")
	var header [8]byte
	if descriptions == nil {
		return nil
	}
	if _, err := io.ReadFull(descriptions, header[:]); err != nil || binary.BigEndian.Uint32(header[4:]) != 1 {
		return nil
	}
	switch codec, _, _ := nextMP4Box(descriptions); codec {
	case "avc1", "avc3", "hvc1", "hev1", "av01", "vp09":
	default:
		return nil
	}

	// Expand decode times, then apply composition offsets before sorting into
	// presentation order. B-frames can be stored in a different order.
	var ticks []int64
	var duration int64
	if !readMP4TimeRuns(mp4Child(samples, "stts"), false, func(count uint32, delta int64) bool {
		if delta <= 0 || uint64(len(ticks))+uint64(count) > 2_000_000 {
			return false
		}
		for i := uint32(0); i < count; i++ {
			ticks = append(ticks, duration)
			duration += delta
		}
		return true
	}) || len(ticks) == 0 {
		return nil
	}
	if offsets := mp4Child(samples, "ctts"); offsets != nil {
		index := 0
		if !readMP4TimeRuns(offsets, true, func(count uint32, offset int64) bool {
			if uint64(count) > uint64(len(ticks)-index) {
				return false
			}
			for i := 0; i < int(count); i++ {
				ticks[index] += offset
				index++
			}
			return true
		}) || index != len(ticks) {
			return nil
		}
		sort.Slice(ticks, func(i, j int) bool { return ticks[i] < ticks[j] })
	}

	// A single edit can remove the initial decoder delay. Leave files with
	// gaps, trims or other edits to the existing playback conversion.
	var origin int64
	if edit := mp4Child(track, "edts"); edit != nil {
		mediaStart, movieDuration, ok := mp4TrackEdit(mp4Child(edit, "elst"))
		if !ok || movieScale == 0 {
			return nil
		}
		editDuration := float64(movieDuration) / float64(movieScale)
		trackDuration := float64(duration) / float64(scale)
		if editDuration < trackDuration-1/float64(movieScale) || editDuration > trackDuration+1/float64(movieScale) {
			return nil
		}
		origin = mediaStart
	}
	if ticks[0] != origin || ticks[len(ticks)-1]-origin >= duration {
		return nil
	}
	times := make([]float64, len(ticks))
	for i, tick := range ticks {
		if i > 0 && tick <= ticks[i-1] {
			return nil
		}
		times[i] = float64(tick-origin) / float64(scale)
	}
	return &mp4PlaybackTimeline{FrameTimes: times, Duration: float64(duration) / float64(scale)}
}

func readMP4TimeRuns(box *io.SectionReader, composition bool, visit func(uint32, int64) bool) bool {
	var row [8]byte
	if box == nil {
		return false
	}
	if _, err := io.ReadFull(box, row[:]); err != nil {
		return false
	}
	version, entries := row[0], binary.BigEndian.Uint32(row[4:])
	if version != 0 && !(composition && version == 1) || int64(entries)*8 != box.Size()-8 {
		return false
	}
	for i := uint32(0); i < entries; i++ {
		if _, err := io.ReadFull(box, row[:]); err != nil {
			return false
		}
		delta := int64(binary.BigEndian.Uint32(row[4:]))
		if version == 1 {
			delta = int64(int32(delta))
		}
		if !visit(binary.BigEndian.Uint32(row[:4]), delta) {
			return false
		}
	}
	return true
}

func mp4Timescale(box *io.SectionReader) uint32 {
	var version [1]byte
	var field [4]byte
	if box == nil {
		return 0
	}
	if _, err := box.ReadAt(version[:], 0); err != nil {
		return 0
	}
	var offset int64
	switch version[0] {
	case 0:
		offset = 12
	case 1:
		offset = 20
	default:
		return 0
	}
	if _, err := box.ReadAt(field[:], offset); err != nil {
		return 0
	}
	return binary.BigEndian.Uint32(field[:])
}

func mp4TrackEdit(box *io.SectionReader) (mediaStart int64, movieDuration uint64, ok bool) {
	var header [8]byte
	var edit [20]byte
	if box == nil {
		return 0, 0, false
	}
	if _, err := io.ReadFull(box, header[:]); err != nil || binary.BigEndian.Uint32(header[4:]) != 1 {
		return 0, 0, false
	}
	switch header[0] {
	case 0:
		if _, err := io.ReadFull(box, edit[:12]); err == nil && binary.BigEndian.Uint32(edit[8:12]) == 1<<16 {
			return int64(int32(binary.BigEndian.Uint32(edit[4:8]))), uint64(binary.BigEndian.Uint32(edit[:4])), true
		}
	case 1:
		if _, err := io.ReadFull(box, edit[:]); err == nil && binary.BigEndian.Uint32(edit[16:]) == 1<<16 {
			return int64(binary.BigEndian.Uint64(edit[8:16])), binary.BigEndian.Uint64(edit[:8]), true
		}
	}
	return 0, 0, false
}

func mp4Child(box *io.SectionReader, path ...string) *io.SectionReader {
	for _, name := range path {
		_, _ = box.Seek(0, io.SeekStart)
		for {
			kind, child, err := nextMP4Box(box)
			if err != nil {
				return nil
			}
			if kind == name {
				box = child
				break
			}
		}
	}
	return box
}

func nextMP4Box(parent *io.SectionReader) (string, *io.SectionReader, error) {
	start, _ := parent.Seek(0, io.SeekCurrent)
	var header [16]byte
	if _, err := io.ReadFull(parent, header[:8]); err != nil {
		return "", nil, err
	}
	size := uint64(binary.BigEndian.Uint32(header[:4]))
	var headerSize uint64 = 8
	switch size {
	case 0:
		size = uint64(parent.Size() - start)
	case 1:
		if _, err := io.ReadFull(parent, header[8:]); err != nil {
			return "", nil, err
		}
		size = binary.BigEndian.Uint64(header[8:])
		headerSize = 16
	}
	if size < headerSize || size > uint64(parent.Size()-start) {
		return "", nil, errors.New("invalid MP4 box size")
	}
	_, _ = parent.Seek(start+int64(size), io.SeekStart)
	return string(header[4:8]), io.NewSectionReader(parent, start+int64(headerSize), int64(size-headerSize)), nil
}
