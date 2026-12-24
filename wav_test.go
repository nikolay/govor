package main

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestWriteWAV(t *testing.T) {
	// More samples than fit in one of writeWAV's 32 KB chunks.
	samples := make([]int16, 40000)
	for i := range samples {
		samples[i] = int16(i*7 - 32768)
	}
	var buf bytes.Buffer
	if err := writeWAV(&buf, 22050, samples); err != nil {
		t.Fatal(err)
	}

	var got struct {
		RIFF          [4]byte
		Size          uint32
		WAVE, Fmt     [4]byte
		FmtSize       uint32
		Format        uint16
		Channels      uint16
		SampleRate    uint32
		ByteRate      uint32
		BlockAlign    uint16
		BitsPerSample uint16
		Data          [4]byte // web/app.js expects this at byte 36
		DataSize      uint32
	}
	want := got
	copy(want.RIFF[:], "RIFF")
	copy(want.WAVE[:], "WAVE")
	copy(want.Fmt[:], "fmt ")
	copy(want.Data[:], "data")
	want.Size, want.DataSize = 36+80000, 80000
	want.FmtSize, want.Format, want.Channels = 16, 1, 1
	want.SampleRate, want.ByteRate = 22050, 44100
	want.BlockAlign, want.BitsPerSample = 2, 16

	if err := binary.Read(&buf, binary.LittleEndian, &got); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("header\n got %+v\nwant %+v", got, want)
	}

	data := make([]int16, len(samples))
	if err := binary.Read(&buf, binary.LittleEndian, data); err != nil {
		t.Fatal(err)
	}
	for i := range samples {
		if data[i] != samples[i] {
			t.Fatalf("sample %d is %d, want %d", i, data[i], samples[i])
		}
	}
	if buf.Len() != 0 {
		t.Errorf("%d bytes after the data chunk", buf.Len())
	}
}
