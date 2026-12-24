package main

import (
	"os"
	"strings"
	"testing"
	"unicode/utf8"
)

// These tests run the original machine code from the disk image in a small
// 6502 emulator and require the Go model to click the speaker on exactly the
// same cycles.

// loadOriginal reads the "gowor" program from the DOS 3.3 disk image and
// returns memory as it looks after loading it at $0801.
func loadOriginal(t testing.TB) *[0x10000]byte {
	t.Helper()
	disk, err := os.ReadFile("original/GOVOR.dsk")
	if err != nil {
		t.Fatal(err)
	}
	sector := func(track, sec byte) []byte {
		off := (int(track)*16 + int(sec)) * 256
		return disk[off : off+256]
	}
	const nameLen = 30
	name := "gowor" + strings.Repeat(" ", nameLen-len("gowor"))
	vtoc := sector(17, 0)
	for ct, cs := vtoc[1], vtoc[2]; ct != 0; {
		catalog := sector(ct, cs)
		for off := 0x0B; off < 0x100; off += 0x23 {
			entry := catalog[off : off+0x23]
			got := make([]byte, nameLen)
			for i := range got {
				got[i] = entry[3+i] & 0x7F
			}
			if string(got) != name {
				continue
			}
			var file []byte
			for tt, ts := entry[0], entry[1]; tt != 0; {
				list := sector(tt, ts)
				for i := 0x0C; i < 0x100; i += 2 {
					if list[i] != 0 {
						file = append(file, sector(list[i], list[i+1])...)
					}
				}
				tt, ts = list[1], list[2]
			}
			size := int(file[0]) | int(file[1])<<8
			mem := new([0x10000]byte)
			copy(mem[0x0801:], file[2:2+size])
			// The Apple II monitor's WAIT routine, which lives in ROM.
			copy(mem[0xFCA8:], []byte{
				0x38,       // SEC
				0x48,       // PHA
				0xE9, 0x01, // SBC #1
				0xD0, 0xFC, // BNE
				0x68,       // PLA
				0xE9, 0x01, // SBC #1
				0xD0, 0xF6, // BNE
				0x60, // RTS
			})
			return mem
		}
		ct, cs = catalog[1], catalog[2]
	}
	t.Fatal("gowor not found in the disk catalog")
	return nil
}

// charset lists the characters of codes $5B-$7A in the original's KOI-7 set.
// It is deliberately independent of letterCodes, which it checks. The dot is
// the unused э.
const charset = "ш.щч_юабцдефгхийклмнопярстужвьъз"

// encode converts text to the original's character codes.
func encode(t testing.TB, text string) []byte {
	t.Helper()
	var codes []byte
	for _, r := range text {
		if i := strings.IndexRune(charset, r); i >= 0 && r != '.' {
			codes = append(codes, byte(0x5B+utf8.RuneCountInString(charset[:i])))
		} else if r < 0x5B {
			codes = append(codes, byte(r))
		} else {
			t.Fatalf("no original character code for %q", r)
		}
	}
	return codes
}

// speakOriginal runs what `&"text"` runs, at the given 1-9 speed, and returns
// the clicks and the total cycle count.
func speakOriginal(t testing.TB, mem *[0x10000]byte, text string, speed int) ([]uint64, uint64) {
	t.Helper()
	codes := encode(t, text)
	if len(codes) > 0xFF {
		t.Fatal("text does not fit in one page")
	}
	const textAddr, returnAddr = 0x4000, 0xFFF0
	u := &cpu6502{mem: *mem, sp: 0xFF}
	u.mem[0x0ADA] = 0x60 // RTS: no screen echo, as set by the & handler
	u.mem[0x09F1] = byte(speed) + '0' - 0x2D
	u.mem[0x08C9] = u.mem[0x09F1]
	copy(u.mem[textAddr:], append(codes, '"'))
	u.mem[0xB8], u.mem[0xB9] = textAddr&0xFF, textAddr>>8
	u.push((returnAddr - 1) >> 8)
	u.push((returnAddr - 1) & 0xFF)
	u.pc = 0x0858 // the quoted-string loop, at the fetch of the first character
	for u.pc != returnAddr {
		u.step()
	}
	return u.clicks, u.cycles
}

func TestMatchesOriginal(t *testing.T) {
	mem := loadOriginal(t)
	check := func(text string, speed int) {
		t.Helper()
		want, wantCycles := speakOriginal(t, mem, text, speed)
		s := NewSynth(44100, speed)
		s.Speak(text)
		if len(s.toggles) != len(want) {
			t.Errorf("%q at speed %d: %d clicks, original has %d", text, speed, len(s.toggles), len(want))
			return
		}
		if len(want) == 0 {
			// Silence has no clicks to compare; allow for the cost of
			// entering and leaving the loop, which is outside the model.
			if diff := int64(s.cycles) - int64(wantCycles); diff < -50 || diff > 50 {
				t.Errorf("%q at speed %d: %d cycles, original takes %d", text, speed, s.cycles, wantCycles)
			}
			return
		}
		for i := range want {
			if got, want := s.toggles[i]-s.toggles[0], want[i]-want[0]; got != want {
				t.Errorf("%q at speed %d: click %d is at cycle %d, original at %d", text, speed, i, got, want)
				return
			}
		}
	}

	for _, r := range strings.Replace(charset, ".", "", 1) + "*+,-.=0123456789 " {
		for speed := 1; speed <= 9; speed++ {
			for _, mark := range []string{"", "/", ":"} {
				check(mark+string(r), speed)
			}
		}
	}
	for _, text := range []string{
		"говореща програма от борислав захариев приятна работа",
		"съешь ли юфка, жълта чиния. 2 + 2 = 4",
		"/ра:бо/та",
		"а _ а, а",
		"0123456789*+-.=",
	} {
		for _, speed := range []int{1, 5, 9} {
			check(text, speed)
		}
	}
	// The speed operand is a single byte: it wraps instead of growing, and 0
	// means 256.
	for _, marks := range []int{7, 8, 9, 100} {
		check("а"+strings.Repeat("/", marks)+"а", 5)
		check("а"+strings.Repeat("/", marks)+" а", 5)
	}
	for _, marks := range []int{23, 24, 25, 60, 200} {
		check("а"+strings.Repeat(":", marks)+"а", 5)
		check("а"+strings.Repeat(":", marks)+" а", 5)
	}
}
