package main

import "fmt"

// cpu6502 is a minimal cycle-counting 6502, just enough to run the original
// program's speech code. Unsupported opcodes panic.
type cpu6502 struct {
	mem         [0x10000]byte
	a, x, y, sp byte
	pc          uint16
	c, z, n     bool
	cycles      uint64
	clicks      []uint64 // cycle timestamps of writes to the speaker, $C030
}

func (u *cpu6502) word(addr byte) uint16 {
	return uint16(u.mem[addr]) | uint16(u.mem[addr+1])<<8
}

func (u *cpu6502) push(v byte) {
	u.mem[0x100+uint16(u.sp)] = v
	u.sp--
}

func (u *cpu6502) pop() byte {
	u.sp++
	return u.mem[0x100+uint16(u.sp)]
}

// index adds an index register to a base address; reads that cross a page
// take an extra cycle.
func (u *cpu6502) index(base uint16, i byte) uint16 {
	addr := base + uint16(i)
	if addr>>8 != base>>8 {
		u.cycles++
	}
	return addr
}

// flags sets N and Z from v and returns it.
func (u *cpu6502) flags(v byte) byte {
	u.z, u.n = v == 0, v >= 0x80
	return v
}

func (u *cpu6502) compare(reg, v byte) {
	u.c = reg >= v
	u.flags(reg - v)
}

func (u *cpu6502) store(addr uint16, v byte) {
	if addr == 0xC030 {
		u.clicks = append(u.clicks, u.cycles)
	}
	u.mem[addr] = v
}

// branch costs 2 cycles, 3 if taken, 4 if the target is on another page.
func (u *cpu6502) branch(taken bool, offset byte) {
	if !taken {
		return
	}
	target := u.pc + uint16(int8(offset))
	u.cycles++
	if target>>8 != u.pc>>8 {
		u.cycles++
	}
	u.pc = target
}

func (u *cpu6502) step() {
	op, b := u.mem[u.pc], u.mem[u.pc+1]
	abs := uint16(b) | uint16(u.mem[u.pc+2])<<8
	// begin accounts for the instruction's length and base cycle count.
	begin := func(length uint16, cycles uint64) {
		u.pc += length
		u.cycles += cycles
	}
	switch op {
	// loads
	case 0xA9:
		begin(2, 2)
		u.a = u.flags(b)
	case 0xA2:
		begin(2, 2)
		u.x = u.flags(b)
	case 0xA0:
		begin(2, 2)
		u.y = u.flags(b)
	case 0xA5:
		begin(2, 3)
		u.a = u.flags(u.mem[b])
	case 0xA6:
		begin(2, 3)
		u.x = u.flags(u.mem[b])
	case 0xAD:
		begin(3, 4)
		u.a = u.flags(u.mem[abs])
	case 0xB9:
		begin(3, 4)
		u.a = u.flags(u.mem[u.index(abs, u.y)])
	case 0xBD:
		begin(3, 4)
		u.a = u.flags(u.mem[u.index(abs, u.x)])
	case 0xA1:
		begin(2, 6)
		u.a = u.flags(u.mem[u.word(b+u.x)])
	case 0xB1:
		begin(2, 5)
		u.a = u.flags(u.mem[u.index(u.word(b), u.y)])
	// stores
	case 0x85:
		begin(2, 3)
		u.mem[b] = u.a
	case 0x86:
		begin(2, 3)
		u.mem[b] = u.x
	case 0x84:
		begin(2, 3)
		u.mem[b] = u.y
	case 0x95:
		begin(2, 4)
		u.mem[b+u.x] = u.a
	case 0x8D:
		begin(3, 4)
		u.store(abs, u.a)
	case 0x8E:
		begin(3, 4)
		u.store(abs, u.x)
	case 0x8C:
		begin(3, 4)
		u.store(abs, u.y)
	// arithmetic and logic
	case 0x29:
		begin(2, 2)
		u.a = u.flags(u.a & b)
	case 0xE9:
		begin(2, 2)
		diff := int(u.a) - int(b)
		if !u.c {
			diff--
		}
		u.c = diff >= 0
		u.a = u.flags(byte(diff))
	case 0x0A:
		begin(1, 2)
		u.c = u.a&0x80 != 0
		u.a = u.flags(u.a << 1)
	case 0x4A:
		begin(1, 2)
		u.c = u.a&1 != 0
		u.a = u.flags(u.a >> 1)
	case 0xC9:
		begin(2, 2)
		u.compare(u.a, b)
	case 0xE0:
		begin(2, 2)
		u.compare(u.x, b)
	case 0xC5:
		begin(2, 3)
		u.compare(u.a, u.mem[b])
	// increments and decrements
	case 0xE6:
		begin(2, 5)
		u.mem[b] = u.flags(u.mem[b] + 1)
	case 0xC6:
		begin(2, 5)
		u.mem[b] = u.flags(u.mem[b] - 1)
	case 0xEE:
		begin(3, 6)
		u.mem[abs] = u.flags(u.mem[abs] + 1)
	case 0xCE:
		begin(3, 6)
		u.mem[abs] = u.flags(u.mem[abs] - 1)
	case 0xE8:
		begin(1, 2)
		u.x = u.flags(u.x + 1)
	case 0xCA:
		begin(1, 2)
		u.x = u.flags(u.x - 1)
	case 0xC8:
		begin(1, 2)
		u.y = u.flags(u.y + 1)
	case 0x88:
		begin(1, 2)
		u.y = u.flags(u.y - 1)
	// transfers, flags, stack
	case 0xAA:
		begin(1, 2)
		u.x = u.flags(u.a)
	case 0xA8:
		begin(1, 2)
		u.y = u.flags(u.a)
	case 0x8A:
		begin(1, 2)
		u.a = u.flags(u.x)
	case 0x38:
		begin(1, 2)
		u.c = true
	case 0xEA:
		begin(1, 2)
	case 0x48:
		begin(1, 3)
		u.push(u.a)
	case 0x68:
		begin(1, 4)
		u.a = u.flags(u.pop())
	// control flow
	case 0xD0:
		begin(2, 2)
		u.branch(!u.z, b)
	case 0xF0:
		begin(2, 2)
		u.branch(u.z, b)
	case 0x10:
		begin(2, 2)
		u.branch(!u.n, b)
	case 0x30:
		begin(2, 2)
		u.branch(u.n, b)
	case 0x4C:
		begin(3, 3)
		u.pc = abs
	case 0x20:
		begin(3, 6)
		ret := u.pc - 1
		u.push(byte(ret >> 8))
		u.push(byte(ret))
		u.pc = abs
	case 0x60:
		begin(1, 6)
		lo, hi := u.pop(), u.pop()
		u.pc = (uint16(lo) | uint16(hi)<<8) + 1
	default:
		panic(fmt.Sprintf("unsupported opcode %02X at $%04X", op, u.pc))
	}
}
