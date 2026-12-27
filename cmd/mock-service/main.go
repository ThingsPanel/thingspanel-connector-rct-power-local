package main

import (
	"encoding/binary"
	"io"
	"log"
	"math"
	"net"
	"os"
	"time"
)

var values = map[uint32]float32{0x91617c58: -250, 0x62fbe7dc: 5200, 0x44d4c533: -12500, 0xb5317b78: 430, 0xaa9aa253: 220, 0xfc724a9e: 12000, 0x68eefd3d: 8000, 0xe96f1844: 180, 0xa59c8428: 4000, 0x400f015b: -75, 0x959930bf: .5, 0x8b4be168: .75, 0x5570401b: 3200, 0xa9033880: 1200}

func crc(p []byte) uint16 {
	c := uint16(0xffff)
	for _, b := range p {
		c ^= uint16(b) << 8
		for i := 0; i < 8; i++ {
			if c&0x8000 != 0 {
				c = c<<1 ^ 0x1021
			} else {
				c <<= 1
			}
		}
	}
	return c
}
func handle(c net.Conn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(15 * time.Second))
	for {
		var req [9]byte
		if _, e := io.ReadFull(c, req[:]); e != nil {
			return
		}
		if req[0] != 0x2b || req[1] != 1 || req[2] != 4 || binary.BigEndian.Uint16(req[7:]) != crc(req[1:7]) {
			return
		}
		id := binary.BigEndian.Uint32(req[3:7])
		v, ok := values[id]
		if !ok {
			return
		}
		b := []byte{5, 8, 0, 0, 0, 0, 0, 0, 0, 0}
		binary.BigEndian.PutUint32(b[2:6], id)
		binary.BigEndian.PutUint32(b[6:10], math.Float32bits(v))
		b = binary.BigEndian.AppendUint16(b, crc(b))
		out := []byte{0, 0x2b}
		for _, x := range b {
			if x == 0x2b || x == 0x2d {
				out = append(out, 0x2d)
			}
			out = append(out, x)
		}
		if _, e := c.Write(out); e != nil {
			return
		}
	}
}
func main() {
	a := os.Getenv("MOCK_LISTEN_ADDR")
	if a == "" {
		a = "127.0.0.1:18899"
	}
	l, e := net.Listen("tcp4", a)
	if e != nil {
		log.Fatal(e)
	}
	defer l.Close()
	for {
		c, e := l.Accept()
		if e != nil {
			log.Fatal(e)
		}
		go handle(c)
	}
}
