package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"strconv"
	"strings"
	"time"
)

const (
	syncByte        byte = 0x2b
	escapeByte      byte = 0x2d
	readCommand     byte = 0x01
	responseCommand byte = 0x05
	// Manufacturer documented protocol; register ID facts are verified against
	// the pinned read-only table used by evcc. No setter/control OID is included.
	gridPower           uint32 = 0x91617c58
	gridImport          uint32 = 0x62fbe7dc
	gridExport          uint32 = 0x44d4c533
	pvAPower            uint32 = 0xb5317b78
	pvBPower            uint32 = 0xaa9aa253
	pvAEnergy           uint32 = 0xfc724a9e
	pvBEnergy           uint32 = 0x68eefd3d
	extPVPower          uint32 = 0xe96f1844
	extPVEnergy         uint32 = 0xa59c8428
	battPower           uint32 = 0x400f015b
	battSOC             uint32 = 0x959930bf
	battSOC2            uint32 = 0x8b4be168
	battChargeEnergy    uint32 = 0x5570401b
	battDischargeEnergy uint32 = 0xa9033880
)

type sample struct {
	ID, Name string
	Values   map[string]any
	Observed time.Time
	Err      error
}
type pollError struct {
	reason     string
	retryAfter time.Duration
}

func (e *pollError) Error() string { return e.reason }

var bootloader = errors.New("firmware bootloader signal detected; pause polling")

func readAllowed(id uint32) bool {
	switch id {
	case gridPower, gridImport, gridExport, pvAPower, pvBPower, pvAEnergy, pvBEnergy, extPVPower, extPVEnergy, battPower, battSOC, battSOC2, battChargeEnergy, battDischargeEnergy:
		return true
	}
	return false
}

// CRC16 CCITT-FALSE on the unescaped command/length/id/data. The manufacturer
// adds one zero byte to CRC input if its length is odd; never add it on wire.
func checksum(input []byte) uint16 {
	crc := uint16(0xffff)
	feed := func(x byte) {
		crc ^= uint16(x) << 8
		for i := 0; i < 8; i++ {
			if crc&0x8000 != 0 {
				crc = (crc << 1) ^ 0x1021
			} else {
				crc <<= 1
			}
		}
	}
	for _, x := range input {
		feed(x)
	}
	if len(input)%2 != 0 {
		feed(0)
	}
	return crc
}
func readFrame(id uint32) ([]byte, error) {
	if !readAllowed(id) {
		return nil, errors.New("unsupported object identifier")
	}
	raw := []byte{readCommand, 4, 0, 0, 0, 0}
	binary.BigEndian.PutUint32(raw[2:], id)
	result := []byte{syncByte}
	// All currently supported fixed READ IDs have non-control CRC bytes.
	for _, b := range raw {
		if b == syncByte || b == escapeByte {
			result = append(result, escapeByte)
		}
		result = append(result, b)
	}
	sum := checksum(raw)
	a, b := byte(sum>>8), byte(sum)
	if a == syncByte || a == escapeByte || b == syncByte || b == escapeByte {
		return nil, errors.New("unsupported ambiguous READ checksum")
	}
	return append(result, a, b), nil
}
func startByte(r *bufio.Reader) (byte, error) {
	for i := 0; i < 4; i++ {
		b, e := r.ReadByte()
		if e != nil {
			return 0, e
		}
		if b == syncByte {
			return b, nil
		}
		if b == 0 {
			continue
		}
		if b == 0x50 {
			var magic [3]byte
			if _, e = io.ReadFull(r, magic[:]); e != nil {
				return 0, e
			}
			if magic == [3]byte{0xf7, 0x05, 0xab} {
				return 0, bootloader
			}
		}
		return 0, errors.New("unexpected leading protocol data")
	}
	return 0, errors.New("missing frame sync")
}
func unescapeByte(r *bufio.Reader) (byte, error) {
	b, e := r.ReadByte()
	if e != nil {
		return 0, e
	}
	if b == syncByte {
		return 0, errors.New("unexpected start in response")
	}
	if b == escapeByte {
		b, e = r.ReadByte()
		if e != nil {
			return 0, e
		}
		if b != syncByte && b != escapeByte {
			return 0, errors.New("invalid escape")
		}
	}
	return b, nil
}
func readResponse(r *bufio.Reader, id uint32) (float64, error) {
	if _, e := startByte(r); e != nil {
		return 0, e
	}
	var raw [10]byte
	for i := range raw {
		b, e := unescapeByte(r)
		if e != nil {
			return 0, e
		}
		raw[i] = b
		if i == 0 && b != responseCommand {
			return 0, errors.New("unexpected response command")
		}
		if i == 1 && b != 8 {
			return 0, errors.New("unexpected float response length")
		}
	}
	// RCT protocol escapes start/escape tokens in data stream. CRC bytes are
	// decoded via the same rule on incoming frames; malformed/ambiguous CRC is
	// rejected, never treated as good data.
	hi, e := unescapeByte(r)
	if e != nil {
		return 0, e
	}
	lo, e := unescapeByte(r)
	if e != nil {
		return 0, e
	}
	if checksum(raw[:]) != uint16(hi)<<8|uint16(lo) {
		return 0, errors.New("response CRC mismatch")
	}
	if binary.BigEndian.Uint32(raw[2:6]) != id {
		return 0, errors.New("response object does not match request")
	}
	value := float64(math.Float32frombits(binary.BigEndian.Uint32(raw[6:])))
	if !finite(value) {
		return 0, errors.New("invalid numeric response")
	}
	return value, nil
}

type rctDialer struct{ nets []*net.IPNet }

func makeRCTDialer(_ rctConfig, nets ...*net.IPNet) *rctDialer { return &rctDialer{nets: nets} }
func (*rctDialer) CloseIdleConnections()                       {}
func blockedAddress(ip net.IP) bool {
	return ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified()
}
func parseAllowCIDRs(raw string) ([]*net.IPNet, error) {
	var networks []*net.IPNet
	for _, v := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' }) {
		_, n, e := net.ParseCIDR(v)
		if e != nil {
			return nil, errors.New("RCT_ALLOWED_CIDRS invalid CIDR")
		}
		bits, _ := n.Mask.Size()
		if bits == 0 {
			return nil, errors.New("universal allowlist forbidden")
		}
		networks = append(networks, n)
	}
	return networks, nil
}
func (d *rctDialer) allowed(ip net.IP) bool {
	if blockedAddress(ip) {
		return false
	}
	if len(d.nets) == 0 {
		return ip.IsLoopback()
	}
	for _, n := range d.nets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}
func (d *rctDialer) connect(ctx context.Context, c rctConfig) (net.Conn, error) {
	ips, e := net.DefaultResolver.LookupIPAddr(ctx, c.Host)
	if e != nil || len(ips) == 0 {
		return nil, errors.New("RCT endpoint DNS resolution failed")
	}
	for _, a := range ips {
		if !d.allowed(a.IP) {
			return nil, errors.New("forbidden destination address")
		}
	}
	dial := net.Dialer{}
	for _, a := range ips {
		connection, e := dial.DialContext(ctx, "tcp", net.JoinHostPort(a.IP.String(), strconv.Itoa(c.Port)))
		if e == nil {
			return connection, nil
		}
	}
	return nil, errors.New("RCT TCP connection failed")
}
func passiveBootCheck(conn net.Conn, r *bufio.Reader, deadline time.Time) error {
	until := time.Now().Add(600 * time.Millisecond)
	if deadline.Before(until) {
		until = deadline
	}
	if e := conn.SetReadDeadline(until); e != nil {
		return e
	}
	b, e := r.Peek(1)
	if e != nil {
		if n, ok := e.(net.Error); ok && n.Timeout() {
			return nil
		}
		return e
	}
	if len(b) > 0 && b[0] == 0x50 {
		if _, e := startByte(r); errors.Is(e, bootloader) {
			return bootloader
		}
	}
	// Do not send requests on an unsolicited/unknown stream.
	return errors.New("unsolicited data before request")
}
func poll(ctx context.Context, c rctConfig, d *rctDialer, now time.Time) ([]sample, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(c.TimeoutSeconds)*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	conn, e := d.connect(ctx, c)
	if e != nil {
		return nil, e
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	reader := bufio.NewReaderSize(conn, 512)
	if e = passiveBootCheck(conn, reader, deadline); e != nil {
		if errors.Is(e, bootloader) {
			return nil, &pollError{"firmware maintenance detected", time.Hour}
		}
		return nil, e
	}
	if e = conn.SetDeadline(deadline); e != nil {
		return nil, e
	}
	var ids []uint32
	switch c.Usage {
	case "grid":
		ids = []uint32{gridPower, gridImport, gridExport}
	case "pv":
		ids = []uint32{pvAPower, pvBPower, pvAEnergy, pvBEnergy}
		if c.ExternalPower {
			ids = append(ids, extPVPower, extPVEnergy)
		}
	case "battery":
		ids = []uint32{battPower, battSOC, battChargeEnergy, battDischargeEnergy}
		if c.SecondaryCapacity > 0 {
			ids = append(ids, battSOC2)
		}
	default:
		return nil, errors.New("unsupported profile")
	}
	values := map[uint32]float64{}
	for _, id := range ids {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		frame, e := readFrame(id)
		if e != nil {
			return nil, e
		}
		if n, e := conn.Write(frame); e != nil || n != len(frame) {
			return nil, errors.New("incomplete read request")
		}
		v, e := readResponse(reader, id)
		if e != nil {
			if errors.Is(e, bootloader) {
				return nil, &pollError{"firmware maintenance detected", time.Hour}
			}
			return nil, fmt.Errorf("read response failed: %w", e)
		}
		values[id] = v
	}
	out, e := mapValues(c, values)
	if e != nil {
		return nil, e
	}
	return []sample{{ID: c.StaticDeviceID, Name: "RCT Power " + c.Usage + " " + c.StaticDeviceID, Observed: now.UTC(), Values: out}}, nil
}
func mapValues(c rctConfig, v map[uint32]float64) (map[string]any, error) {
	nonnegative := func(ids ...uint32) bool {
		for _, id := range ids {
			x, ok := v[id]
			if !ok || !finite(x) || x < 0 {
				return false
			}
		}
		return true
	}
	switch c.Usage {
	case "grid":
		if !nonnegative(gridImport) || v[gridExport] > 0 {
			return nil, errors.New("unexpected grid counter signs")
		}
		return map[string]any{"grid_power_w": v[gridPower], "import_energy_kwh": v[gridImport] / 1000, "export_energy_kwh": -v[gridExport] / 1000}, nil
	case "pv":
		if !nonnegative(pvAEnergy, pvBEnergy) {
			return nil, errors.New("invalid PV energy")
		}
		power, energy := v[pvAPower]+v[pvBPower], v[pvAEnergy]+v[pvBEnergy]
		out := map[string]any{"pv_a_power_w": v[pvAPower], "pv_b_power_w": v[pvBPower]}
		if c.ExternalPower {
			if !nonnegative(extPVEnergy) {
				return nil, errors.New("invalid external energy")
			}
			power += v[extPVPower]
			energy += v[extPVEnergy]
			out["external_pv_power_w"] = v[extPVPower]
		}
		if !finite(power) || !finite(energy) {
			return nil, errors.New("PV aggregate overflow")
		}
		out["pv_power_w"], out["pv_energy_kwh"] = power, energy/1000
		return out, nil
	case "battery":
		if !nonnegative(battChargeEnergy, battDischargeEnergy, battSOC) || v[battSOC] > 1 {
			return nil, errors.New("invalid battery counters or SoC")
		}
		soc := v[battSOC]
		if c.SecondaryCapacity > 0 {
			if !nonnegative(battSOC2) || v[battSOC2] > 1 {
				return nil, errors.New("invalid second SoC")
			}
			soc = (soc*c.PrimaryCapacity + v[battSOC2]*c.SecondaryCapacity) / (c.PrimaryCapacity + c.SecondaryCapacity)
		}
		if !finite(soc) || soc < 0 || soc > 1 {
			return nil, errors.New("invalid combined SoC")
		}
		return map[string]any{"battery_power_w": v[battPower], "soc_pct": soc * 100, "charged_energy_kwh": v[battChargeEnergy] / 1000, "discharged_energy_kwh": v[battDischargeEnergy] / 1000}, nil
	}
	return nil, errors.New("unsupported profile")
}
