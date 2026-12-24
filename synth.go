package main

import (
	"math"
	"unicode"
)

// The synthesizer is a faithful timing model of the 6502 playback routine at
// $09AD in the original program. That routine reads a stream of delay values,
// toggling the Apple II speaker ($C030) before waiting out each one; the
// waveform is therefore a square wave whose edge spacing is the data.
// original_test.go checks it click for click against the original code.
//
// Two encodings exist:
//
//   - byte mode: each data byte is one delay (1-255 units; 0 means a 256-unit
//     silent gap with no toggle). Used for voiced sounds (vowels, л, м, н...).
//   - nibble mode (segment starts with $FF): each byte packs two delays of
//     1-15 units, high nibble first. Used for the unvoiced fricatives and
//     stops (с, ш, ф, х, ц, ч, т, к), which need fast, noisy toggling.
//
// The first byte of every segment (after the optional $FF) is a repeat count:
// the segment body is played that many times, which is how the longer voiced
// sounds (ж, з) get their length.
//
// One delay unit is the inner loop at $09F0: LDX #speed / DEX / BNE / DEY /
// BNE = 5*speed+6 CPU cycles. The "speed" immediate operand is self-modified
// by the program: digit commands set its default (1-9 -> 4-12, default 8) and
// the in-text characters '/' and ':' decrement/increment it for the next
// letter only. It is a single byte: it wraps, and 0 counts as 256.
//
// The "+= n" cycle counts below come from the disassembly in docs/. Taken
// branches cost 3 cycles, or 4 where they cross between $09xx and $0Axx.

const cpuHz = 1020484.0 // effective Apple II / Pravetz 82 CPU clock

type segment struct {
	start, end uint16 // offsets into soundData, [start, end)
}

// Synth accumulates speaker toggle events measured in CPU cycles and renders
// them to PCM samples.
type Synth struct {
	SampleRate int

	defaultSpeed uint8 // operand reloaded into the delay loop after every letter
	speed        uint8 // current delay-loop operand ($09F1)

	cycles  uint64   // running CPU cycle count
	toggles []uint64 // cycle timestamps of speaker toggles
}

// NewSynth creates a synthesizer. speed is the original program's 1-9 scale
// (the &1...&9 commands); 5 is the default.
func NewSynth(sampleRate, speed int) *Synth {
	if speed < 1 {
		speed = 1
	}
	if speed > 9 {
		speed = 9
	}
	s := &Synth{SampleRate: sampleRate}
	// The digit command at $082C computes char - $2D: '1'..'9' -> 4..12.
	s.defaultSpeed = uint8(speed + 3)
	s.speed = s.defaultSpeed
	return s
}

// unit is the duration in cycles of one delay count (one DEY iteration of the
// loop at $09F0, including its inner LDX #speed countdown).
func (s *Synth) unit() uint64 {
	n := uint64(s.speed)
	if n == 0 {
		n = 256
	}
	return 5*n + 6
}

// delay models the delay subroutine for a count n (a stored value of 0 means
// 256). The final BNE falls through, costing one cycle less.
func (s *Synth) delay(n int) {
	if n == 0 {
		n = 256
	}
	s.cycles += uint64(n)*s.unit() - 1
}

// toggle records a speaker flip (the STX $C030 / STX $C020 pair).
func (s *Synth) toggle() {
	s.cycles += 4
	s.toggles = append(s.toggles, s.cycles)
	s.cycles += 4
}

// top models the pointer-vs-end comparison at $09CF. When only the low bytes
// match, the high-byte compare runs too.
func (s *Synth) top(ptr, end uint16) {
	if byte(ptr) == byte(end) {
		s.cycles += 16
	} else {
		s.cycles += 9
	}
}

// step advances the data pointer, modelling INC $06 / BNE (+ INC $07 on page
// crossings).
func (s *Synth) step(ptr uint16) uint16 {
	ptr++
	if byte(ptr) == 0 {
		s.cycles += 16 // INC, BNE not taken, INC hi, BNE
	} else {
		s.cycles += 9 // INC, BNE taken
	}
	return ptr
}

// playSegment models one call of the routine at $09AD.
func (s *Synth) playSegment(seg segment) {
	ptr, end := seg.start, seg.end
	if ptr >= end || int(end) > len(soundData) {
		return
	}

	nibbleMode := false
	s.cycles += 18 // entry preamble through the $FF check
	if soundData[ptr] == 0xFF {
		nibbleMode = true
		ptr++
		s.cycles += 11
	} else {
		s.cycles += 3
	}
	repeat := soundData[ptr]
	ptr++
	s.cycles += 25 // read repeat count, save restart pointer

	body := ptr
	restarted := false
	for {
		for ptr = body; ptr != end; {
			// A restart jumps straight to the byte fetch, past the compare.
			if !restarted {
				s.top(ptr, end)
			}
			restarted = false
			v := soundData[ptr]
			if v == 0 {
				// LDA, BNE not taken, shift high nibble out, BEQ taken
				s.cycles += 25
				s.delay(0) // 256 silent units, no toggle
				s.cycles += 7
			} else if nibbleMode {
				s.cycles += 23 // LDA, BNE, STA $1B, AND, 4xLSR, TAY
				if hi := int(v >> 4); hi != 0 {
					s.cycles += 2
					s.toggle()
					s.delay(hi)
				} else {
					s.cycles += 3
					s.delay(0)
				}
				s.cycles += 5 + 5 // LDA $1B, BEQ not taken, STY, AND
				if lo := int(v & 0x0F); lo != 0 {
					s.cycles += 8 // BNE, TAY, BEQ not taken
					s.toggle()
					s.delay(lo)
					s.cycles += 7 // LDA $1B (now 0), BEQ taken
				} else {
					s.cycles += 2
				}
			} else {
				s.cycles += 12 // LDA, BNE to TAY, BEQ not taken
				s.toggle()
				s.delay(int(v))
				s.cycles += 7 // LDA $1B (0), BEQ taken
			}
			ptr = s.step(ptr)
		}
		s.cycles += 18 // end-of-segment compare
		repeat--       // DEC; a count of 0 would wrap to 256 plays
		if repeat == 0 {
			s.cycles += 14 // DEC, BEQ, RTS
			return
		}
		s.cycles += 22 // DEC, reload pointer, JMP $09DB
		restarted = true
	}
}

// wait returns the cycles burned by a call to the monitor's WAIT routine
// ($FCA8): (26 + 27a + 5a^2)/2, including the JSR.
func wait(a uint8) uint64 {
	if a == 0 {
		// A wraps to 255 after 255 more inner loops; the borrow that leaves
		// behind then shortens the next pass by one.
		return wait(255) + 1281
	}
	n := uint64(a)
	return (26 + 27*n + 5*n*n) / 2
}

// pause models the inter-word pause for ' ': the loop at $0870 calls WAIT
// with arguments 8*speed, 8*speed, 8*speed-1, ..., 2.
func (s *Synth) pause() {
	a := 8 * s.speed // three ASLs, so the high bits are lost
	s.cycles += 12   // LDA, 3xASL, TAX
	for x := a; ; {
		s.cycles += wait(a) + 7 // JSR $FCA8, TXA, DEX, BNE
		a = x
		x--
		if x == 0 {
			break
		}
	}
	s.cycles += 5 // last BNE not taken, RTS
}

// playCode speaks a single Pravetz 82 character code, modelling $086C. The
// code is matched against each special character in turn, so the later ones
// take longer to reach.
func (s *Synth) playCode(code byte) {
	switch code {
	case 0x00: // padding in symbolWords
		s.cycles += 30
		return
	case 0x20:
		s.cycles += 4
		s.pause()
		return
	case '/': // raise pitch of the next letter
		s.cycles += 21
		s.speed--
		return
	case ':': // lower pitch of the next letter
		s.cycles += 26
		s.speed++
		return
	}
	seg, ok := segments[code]
	if !ok {
		return
	}
	s.cycles += 127 // compares and table load, $086C-$08C5
	s.playSegment(seg)
	s.speed = s.defaultSpeed // LDX #default / STX $09F1 after every letter
	s.cycles += 12
}

// playWord speaks the word for a digit or symbol, modelling $089E and $0AAD.
func (s *Synth) playWord(symbol rune) {
	s.cycles += 47
	fetch := uint64(10) // LDA $0AF0,X, JSR $086C
	if symbol >= ',' {
		fetch++ // the indexed read crosses into $0Bxx from the third slot on
	}
	for _, code := range symbolWords[symbol] {
		s.cycles += fetch
		s.playCode(code)
		s.cycles += 15 // INC, LDX, TXA, AND, BNE
	}
	s.cycles += 5 // last BNE not taken, RTS
}

// letterCodes maps Bulgarian Cyrillic letters to the Pravetz 82 character
// codes the original program indexes its table with.
var letterCodes = map[rune]byte{
	'а': 0x61, 'б': 0x62, 'в': 0x77, 'г': 0x67, 'д': 0x64, 'е': 0x65,
	'ж': 0x76, 'з': 0x7A, 'и': 0x69, 'й': 0x6A, 'к': 0x6B, 'л': 0x6C,
	'м': 0x6D, 'н': 0x6E, 'о': 0x6F, 'п': 0x70, 'р': 0x72, 'с': 0x73,
	'т': 0x74, 'у': 0x75, 'ф': 0x66, 'х': 0x68, 'ц': 0x63, 'ч': 0x5E,
	'ш': 0x5B, 'щ': 0x5D, 'ъ': 0x79, 'ь': 0x78, 'ю': 0x60, 'я': 0x71,

	'ѝ': 0x69, // stressed и: not in the original set, but common in Bulgarian
}

// Speak processes a text the way the original handles a quoted string:
// Cyrillic letters play their sound segments, spaces pause, digits and the
// symbols * + , - . = are spelled out as words, '/' and ':' tweak the pitch
// of the following letter, and everything else is ignored.
func (s *Synth) Speak(text string) {
	for _, r := range text {
		switch r {
		case ' ', '\t', '\n', '\r':
			s.playCode(0x20)
		case '/', ':', '_':
			s.playCode(byte(r))
		case '=': // the original remaps '=' to the "равно" slot of '/'
			s.cycles += 10
			s.playWord('/')
		default:
			if _, ok := symbolWords[r]; ok {
				s.playWord(r)
			} else if code, ok := letterCodes[unicode.ToLower(r)]; ok {
				s.playCode(code)
			} else {
				continue // ignored, as in the original
			}
		}
		s.cycles += 41 // the character loop, $0855-$0869
	}
}

// Render converts the recorded toggle events into 16-bit PCM samples. Each
// sample is the speaker level averaged over the sample period: clicks can be
// less than 4 samples apart, and rounding them to whole samples would add
// audible noise.
//
// The speaker is a two-state device; a first-order high-pass filter removes
// the DC offset the raw square wave would otherwise carry, which also roughly
// matches how the real speaker cone relaxes during silence.
func (s *Synth) Render() []int16 {
	// quarter second of lead-in/lead-out silence
	pad := uint64(cpuHz / 4)
	total := s.cycles + 2*pad
	n := int(float64(total) / cpuHz * float64(s.SampleRate))

	out := make([]int16, n)
	cyclesPerSample := cpuHz / float64(s.SampleRate)

	// ~20 Hz DC-blocking high-pass
	rc := 1.0 / (2 * math.Pi * 20.0)
	dt := 1.0 / float64(s.SampleRate)
	alpha := rc / (rc + dt)

	toggles := s.toggles
	level := 0.5
	prev, hp := level, 0.0
	for i := range out {
		pos, end := float64(i)*cyclesPerSample, float64(i+1)*cyclesPerSample
		area := 0.0
		for len(toggles) > 0 {
			t := float64(toggles[0] + pad)
			if t >= end {
				break
			}
			area += (t - pos) * level
			pos = t
			level = -level
			toggles = toggles[1:]
		}
		x := (area + (end-pos)*level) / cyclesPerSample

		hp = alpha * (hp + x - prev)
		prev = x
		v := hp * 0.8
		if v > 1 {
			v = 1
		} else if v < -1 {
			v = -1
		}
		out[i] = int16(v * 32767)
	}
	return out
}
