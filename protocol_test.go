package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	sdk "github.com/thingspanel/device-connector-sdk-go"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testHex(t *testing.T, s string) []byte {
	t.Helper()
	b, e := hex.DecodeString(s)
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func TestDocumentedReadGoldenVectors(t *testing.T) {
	for id, want := range map[uint32]string{battPower: "2b0104400f015b58b4", battSOC: "2b0104959930bf0d65"} {
		got, e := readFrame(id)
		if e != nil || !bytes.Equal(got, testHex(t, want)) {
			t.Fatalf("golden read mismatch %x %v", got, e)
		}
	}
	// Independently documented rctclient observed SOC response from protocol overview.
	v, e := readResponse(bufio.NewReader(bytes.NewReader(testHex(t, "002b0508959930bf3e97b1919c86"))), battSOC)
	if e != nil || math.Abs(v-.296) > 0.001 {
		t.Fatalf("golden response mismatch %.6f %v", v, e)
	}
	if _, e := readFrame(0x12345678); e == nil {
		t.Fatal("unknown OID encoded")
	}
}
func testResponse(id uint32, value float32) []byte {
	body := []byte{5, 8, 0, 0, 0, 0, 0, 0, 0, 0}
	binary.BigEndian.PutUint32(body[2:6], id)
	binary.BigEndian.PutUint32(body[6:], math.Float32bits(value))
	body = binary.BigEndian.AppendUint16(body, checksum(body))
	out := []byte{0, 0x2b}
	for _, b := range body {
		if b == 0x2b || b == 0x2d {
			out = append(out, 0x2d)
		}
		out = append(out, b)
	}
	return out
}
func TestStrictResponseDecoder(t *testing.T) {
	// A synthetic raw float containing escaped bytes, and separate incomplete frames.
	valid := testResponse(battSOC, math.Float32frombits(0x3e2b2d00))
	v, e := readResponse(bufio.NewReader(bytes.NewReader(valid)), battSOC)
	if e != nil || math.Float32bits(float32(v)) != 0x3e2b2d00 {
		t.Fatal("escaped response rejected", e)
	}
	corrupt := append([]byte(nil), valid...)
	corrupt[len(corrupt)-1] ^= 1
	for name, data := range map[string][]byte{"CRC": corrupt, "length": testHex(t, "2b0509"), "wrong-id": testResponse(battPower, 42), "nonfinite": testResponse(battSOC, float32(math.NaN())), "truncated": valid[:5], "invalid-escape": testHex(t, "2b052d00"), "unexpected-command": testHex(t, "2b0208")} {
		t.Run(name, func(t *testing.T) {
			if _, e := readResponse(bufio.NewReader(bytes.NewReader(data)), battSOC); e == nil {
				t.Fatal("bad frame accepted")
			}
		})
	}
	if _, e := readResponse(bufio.NewReader(bytes.NewReader(testHex(t, "50f705ab"))), battSOC); e != bootloader {
		t.Fatal("firmware signal not detected")
	}
}

type fixture struct {
	addr     string
	requests atomic.Int32
	fail     atomic.Bool
	boot     atomic.Bool
	listener net.Listener
	wg       sync.WaitGroup
}

func startFixture(t *testing.T) *fixture {
	t.Helper()
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	f := &fixture{addr: l.Addr().String(), listener: l}
	f.wg.Add(1)
	go func() {
		defer f.wg.Done()
		for {
			conn, e := l.Accept()
			if e != nil {
				return
			}
			f.wg.Add(1)
			go func() {
				defer f.wg.Done()
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
				if f.boot.Load() {
					_, _ = conn.Write([]byte{0x50, 0xf7, 0x05, 0xab})
					var b [1]byte
					if n, _ := conn.Read(b[:]); n > 0 {
						f.requests.Add(1)
						t.Error("read sent during bootloader")
					}
					return
				}
				values := map[uint32]float32{gridPower: -250, gridImport: 5200, gridExport: -12500, pvAPower: 430, pvBPower: 220, pvAEnergy: 12000, pvBEnergy: 8000, extPVPower: 180, extPVEnergy: 4000, battPower: -75, battSOC: .5, battSOC2: .75, battChargeEnergy: 3200, battDischargeEnergy: 1200}
				for {
					var req [9]byte
					if _, e := io.ReadFull(conn, req[:]); e != nil {
						return
					}
					f.requests.Add(1)
					if req[0] != 0x2b || req[1] != 1 || req[2] != 4 {
						t.Error("non-read command sent")
						return
					}
					id := binary.BigEndian.Uint32(req[3:7])
					want, e := readFrame(id)
					if e != nil || !bytes.Equal(want, req[:]) {
						t.Error("unknown/malformed read ID")
						return
					}
					if f.fail.Load() && id == gridExport {
						return
					}
					val, ok := values[id]
					if !ok {
						t.Error("unknown read object")
						return
					}
					resp := testResponse(id, val)
					if _, e = conn.Write(resp[:3]); e != nil {
						return
					}
					if _, e = conn.Write(resp[3:]); e != nil {
						return
					}
				}
			}()
		}
	}()
	t.Cleanup(func() { _ = l.Close(); f.wg.Wait() })
	return f
}
func voucher(addr, usage string) map[string]any {
	host, port, _ := net.SplitHostPort(addr)
	p, _ := strconv.Atoi(port)
	return map[string]any{"rct_config": map[string]any{"host": host, "port": p, "usage": usage, "physical_id": "asset-rct"}, "remote_id": "asset-rct"}
}
func configured(t *testing.T, v map[string]any) rctConfig {
	t.Helper()
	c, e := parseConfig(v)
	if e != nil {
		t.Fatal(e)
	}
	return c
}
func TestFixtureAllProfilesAndFailure(t *testing.T) {
	f := startFixture(t)
	ctx := context.Background()
	for _, usage := range []string{"grid", "pv", "battery"} {
		c := configured(t, voucher(f.addr, usage))
		if usage == "pv" {
			c.ExternalPower = true
		}
		if usage == "battery" {
			c.PrimaryCapacity = 10
			c.SecondaryCapacity = 5
		}
		a, e := poll(ctx, c, makeRCTDialer(c), time.Now())
		if e != nil || len(a) != 1 {
			t.Fatalf("%s: %v", usage, e)
		}
		var expected map[string]float64
		switch usage {
		case "grid":
			expected = map[string]float64{"grid_power_w": -250, "import_energy_kwh": 5.2, "export_energy_kwh": 12.5}
		case "pv":
			expected = map[string]float64{"pv_power_w": 830, "external_pv_power_w": 180, "pv_energy_kwh": 24}
		case "battery":
			expected = map[string]float64{"battery_power_w": -75, "soc_pct": 58.3333333333, "charged_energy_kwh": 3.2, "discharged_energy_kwh": 1.2}
		}
		for k, w := range expected {
			v, ok := a[0].Values[k].(float64)
			if !ok || math.Abs(v-w) > 1e-8 {
				t.Fatalf("%s: %#v expected %f", k, a[0].Values[k], w)
			}
		}
	}
	c := configured(t, voucher(f.addr, "grid"))
	f.fail.Store(true)
	if a, e := poll(ctx, c, makeRCTDialer(c), time.Now()); e == nil || len(a) != 0 {
		t.Fatal("partial result emitted")
	}
	f.fail.Store(false)
	if a, e := poll(ctx, c, makeRCTDialer(c), time.Now()); e != nil || len(a) != 1 {
		t.Fatal("reconnect failed")
	}
}
func TestBootloaderQuarantine(t *testing.T) {
	f := startFixture(t)
	f.boot.Store(true)
	c := configured(t, voucher(f.addr, "grid"))
	a, e := poll(context.Background(), c, makeRCTDialer(c), time.Now())
	pe, ok := e.(*pollError)
	if len(a) != 0 || !ok || pe.retryAfter < time.Hour || f.requests.Load() != 0 {
		t.Fatal("bootloader not blocked/quarantined")
	}
}
func TestConfigNetworkAndDataGuards(t *testing.T) {
	var direct = map[string]any{"rct_config": map[string]any{"host": "169.254.169.254", "usage": "grid", "physical_id": "test"}}
	if _, e := parseConfig(direct); e == nil {
		t.Fatal("metadata allowed")
	}
	f := startFixture(t)
	c := configured(t, voucher(f.addr, "grid"))
	nets, _ := parseAllowCIDRs("192.0.2.0/24")
	if _, e := poll(context.Background(), c, makeRCTDialer(c, nets...), time.Now()); e == nil || f.requests.Load() != 0 {
		t.Fatal("CIDR bypass")
	}
	if _, e := parseAllowCIDRs("::/0"); e == nil {
		t.Fatal("universal network allowed")
	}
	v := voucher(f.addr, "grid")
	v["rct_config"].(map[string]any)["object_id"] = 1
	if _, e := parseConfig(v); e == nil {
		t.Fatal("arbitrary ID accepted")
	}
	v = voucher(f.addr, "grid")
	v["rct_config"].(map[string]any)["usage"] = "curtailer"
	if _, e := parseConfig(v); e == nil {
		t.Fatal("control profile accepted")
	}
	v = voucher(f.addr, "battery")
	v["rct_config"].(map[string]any)["secondary_capacity_kwh"] = 5
	if _, e := parseConfig(v); e == nil {
		t.Fatal("invalid capacity accepted")
	}
	if _, e := mapValues(c, map[uint32]float64{gridPower: 0, gridImport: 0, gridExport: 1}); e == nil {
		t.Fatal("counter sign ignored")
	}
	out, e := mapValues(c, map[uint32]float64{gridPower: 0, gridImport: 0, gridExport: 0})
	if e != nil || out["grid_power_w"] != 0.0 {
		t.Fatal("zero not maintained")
	}
}
func TestSDKDiscoveryBoundCredentialLifecycle(t *testing.T) {
	f := startFixture(t)
	v := voucher(f.addr, "grid")
	c := configured(t, v)
	changed := c
	changed.Host = "192.0.2.130"
	if deviceNumber(c, c.StaticDeviceID) != deviceNumber(changed, changed.StaticDeviceID) || groupKey(c) == groupKey(changed) {
		t.Fatal("identity/cache separation")
	}
	var mu sync.Mutex
	token := "device-1"
	present := true
	platform := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/v1/plugin/service/access/list" || r.Header.Get("Authorization") != "Bearer runtime-only" {
			w.WriteHeader(403)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		items := []any{}
		if present {
			items = append(items, map[string]any{"id": "platform-id", "device_number": "svc-namespaced", "protocol_config": map[string]any{"remote_id": "asset-rct", "device_number": deviceNumber(c, c.StaticDeviceID), "rct_config": "malicious-override"}, "voucher": map[string]any{"username": token}})
		}
		json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"voucher": v, "devices": items}}})
	}))
	defer platform.Close()
	info := sdk.ConnectorInfo{ServiceIdentifier: "rct-power-local", InstanceID: "test", RuntimeToken: "runtime-only", BackendURL: platform.URL}
	h := newHandler(info)
	server := httptest.NewServer(sdk.NewServer(info, h))
	defer server.Close()
	get := func(p string) string {
		r, e := http.Get(server.URL + p)
		if e != nil {
			t.Fatal(e)
		}
		defer r.Body.Close()
		var a any
		if json.NewDecoder(r.Body).Decode(&a) != nil {
			t.Fatal("bad SDK response")
		}
		return marshal(a)
	}
	if !strings.Contains(get("/health"), "rct-power-local") || !strings.Contains(get("/api/v1/form/config"), "rct_config") {
		t.Fatal("SDK entry points failed")
	}
	body := get("/api/v1/plugin/device/list?voucher=" + url.QueryEscape(marshal(v)))
	var wire struct {
		Data sdk.DeviceListResponse `json:"data"`
	}
	if json.Unmarshal([]byte(body), &wire) != nil || len(wire.Data.List) != 1 {
		t.Fatal("discovery failed")
	}
	item := wire.Data.List[0]
	pc := parseMap(item.ProtocolConfig)
	if pc["device_number"] != item.DeviceNumber || pc["remote_id"] != "asset-rct" || len(pc) != 2 || strings.Contains(body, "runtime-only") {
		t.Fatal("identity/credential leakage")
	}
	ctx := context.Background()
	p := sdk.NewPlatformClient(info, nil)
	var states []bool
	var tokens []string
	h.publishOverride = func(id, tok string, payload map[string]any, on bool) error {
		states = append(states, on)
		tokens = append(tokens, tok)
		if id != "platform-id" || (!on && payload != nil) {
			t.Error("wrong platform identity or offline payload")
		}
		return nil
	}
	if e := reconcileOnce(ctx, p, h); e != nil || len(h.jobs()) != 1 {
		t.Fatal("reconcile failed", e)
	}
	old := h.jobs()[0]
	h.runJob(ctx, old)
	h.runJob(ctx, old)
	if len(states) != 1 || !states[0] {
		t.Fatal("initial/cache")
	}
	reset := func(j pollJob) {
		s, e := h.stateFor(j.cfg)
		if e != nil {
			t.Fatal(e)
		}
		s.mu.Lock()
		s.next = time.Time{}
		s.mu.Unlock()
	}
	reset(old)
	f.fail.Store(true)
	h.runJob(ctx, old)
	reset(old)
	f.fail.Store(false)
	h.runJob(ctx, old)
	if len(states) != 3 || states[1] || !states[2] {
		t.Fatal("failure/recovery")
	}
	mu.Lock()
	token = "device-2"
	mu.Unlock()
	if e := reconcileOnce(ctx, p, h); e != nil {
		t.Fatal(e)
	}
	h.runJob(ctx, old)
	if len(states) != 3 {
		t.Fatal("stale generation published")
	}
	fresh := h.jobs()[0]
	reset(fresh)
	h.runJob(ctx, fresh)
	if len(states) != 4 || tokens[3] != "device-2" {
		t.Fatal("MQTT credential rotation")
	}
	mu.Lock()
	present = false
	mu.Unlock()
	if e := reconcileOnce(ctx, p, h); e != nil || len(h.jobs()) != 0 {
		t.Fatal("unbind")
	}
	h.runJob(ctx, fresh)
	if len(states) != 4 {
		t.Fatal("unbound generation sent")
	}
	r, e := http.Post(server.URL+"/api/v1/device/command", "application/json", strings.NewReader(`{"device_id":"platform-id","command":{"set":1}}`))
	if e != nil {
		t.Fatal(e)
	}
	defer r.Body.Close()
	if r.StatusCode >= 200 && r.StatusCode < 300 {
		t.Fatal("control accepted")
	}
}
