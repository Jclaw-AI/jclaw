package call

import (
	"encoding/binary"
	"math"
)

type speechSegmenter struct {
	enabled        bool
	segmentSamples int
	silenceSamples int
	speechSeen     bool
	floorKnown     bool
	floorPrevMin   float64
	floorCurMin    float64
	floorCurFilled int
}

const (
	segmenterSampleRate      = 16000
	segmenterPauseSamples    = segmenterSampleRate * 1
	segmenterMinSegment      = segmenterSampleRate * 4
	segmenterLongSegment     = segmenterSampleRate * 20
	segmenterLongPause       = segmenterSampleRate * 250 / 1000
	segmenterHardSegment     = segmenterSampleRate * 28
	segmenterServerLimit     = segmenterSampleRate * 30
	segmenterIdleFlush       = segmenterSampleRate * 5
	segmenterSpeechThreshold = 400
	segmenterMinThreshold    = 150
	segmenterFloorWindow     = segmenterSampleRate * 3
)

func newSpeechSegmenter(enabled bool) *speechSegmenter {
	return &speechSegmenter{enabled: enabled}
}

func (g *speechSegmenter) feed(pcm []byte) (before, after bool) {
	if g == nil || !g.enabled {
		return false, false
	}
	samples := len(pcm) / 2
	if samples == 0 {
		return false, false
	}
	var sum float64
	for i := 0; i+1 < len(pcm); i += 2 {
		v := float64(int16(binary.LittleEndian.Uint16(pcm[i:])))
		sum += v * v
	}
	rms := math.Sqrt(sum / float64(samples))
	speech := rms >= g.threshold()
	g.trackNoiseFloor(rms, samples)
	if speech && !g.speechSeen && g.segmentSamples >= segmenterIdleFlush {
		before = true
		g.segmentSamples, g.silenceSamples = 0, 0
	}
	g.segmentSamples += samples
	if speech {
		g.speechSeen = true
		g.silenceSamples = 0
	} else {
		g.silenceSamples += samples
	}
	if !g.speechSeen {
		if g.segmentSamples >= segmenterServerLimit {
			g.segmentSamples -= segmenterServerLimit
		}
		return before, false
	}
	after = (g.silenceSamples >= segmenterPauseSamples && g.segmentSamples >= segmenterMinSegment) ||
		(g.segmentSamples >= segmenterLongSegment && g.silenceSamples >= segmenterLongPause) ||
		g.segmentSamples >= segmenterHardSegment
	if after {
		g.segmentSamples, g.silenceSamples, g.speechSeen = 0, 0, false
	}
	return before, after
}

func (g *speechSegmenter) threshold() float64 {
	if !g.floorKnown {
		return segmenterSpeechThreshold
	}
	floor := math.Min(g.floorPrevMin, g.floorCurMin)
	return math.Min(segmenterSpeechThreshold, math.Max(segmenterMinThreshold, floor*3))
}

func (g *speechSegmenter) trackNoiseFloor(rms float64, samples int) {
	if !g.floorKnown {
		g.floorKnown = true
		g.floorPrevMin, g.floorCurMin = rms, rms
	}
	if g.floorCurFilled == 0 || rms < g.floorCurMin {
		g.floorCurMin = rms
	}
	g.floorCurFilled += samples
	if g.floorCurFilled >= segmenterFloorWindow {
		g.floorPrevMin, g.floorCurFilled = g.floorCurMin, 0
	}
}
