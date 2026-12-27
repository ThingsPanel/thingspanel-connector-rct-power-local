package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"regexp"
	"strings"
)

type rctConfig struct {
	Host              string  `json:"host"`
	Port              int     `json:"port"`
	Usage             string  `json:"usage"`
	StaticDeviceID    string  `json:"physical_id"`
	IntervalSeconds   int     `json:"interval_seconds"`
	TimeoutSeconds    int     `json:"timeout_seconds"`
	ExternalPower     bool    `json:"external_power,omitempty"`
	PrimaryCapacity   float64 `json:"primary_capacity_kwh,omitempty"`
	SecondaryCapacity float64 `json:"secondary_capacity_kwh,omitempty"`
}

var assetID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
var hostname = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,252}$`)

func finite(n float64) bool { return !math.IsNaN(n) && !math.IsInf(n, 0) }
func parseConfig(v map[string]any) (rctConfig, error) {
	var c rctConfig
	raw, ok := v["rct_config"]
	if !ok {
		return c, errors.New("rct_config required")
	}
	var b []byte
	switch x := raw.(type) {
	case string:
		b = []byte(x)
	default:
		b, _ = json.Marshal(x)
	}
	if len(b) > 8192 {
		return c, errors.New("config too large")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(&c) != nil || d.Decode(new(any)) != io.EOF {
		return c, errors.New("invalid rct_config")
	}
	for _, k := range []string{"auth_token", "auth_password", "auth_username", "password", "username"} {
		if x := v[k]; x != nil && x != "" {
			return c, errors.New("local RCT read-only protocol does not use credentials")
		}
	}
	if e := c.validate(); e != nil {
		return c, e
	}
	return c, nil
}
func (c *rctConfig) validate() error {
	c.Host = strings.TrimSpace(c.Host)
	if ip := net.ParseIP(c.Host); ip != nil {
		if blockedAddress(ip) {
			return errors.New("forbidden address")
		}
		c.Host = ip.String()
	} else if !hostname.MatchString(c.Host) || strings.Contains(c.Host, "..") || strings.HasSuffix(c.Host, ".") {
		return errors.New("hostname or literal IP required, no URL/path")
	}
	if !assetID.MatchString(c.StaticDeviceID) {
		return errors.New("stable physical asset ID required")
	}
	if c.Port == 0 {
		c.Port = 8899
	}
	if c.IntervalSeconds == 0 {
		c.IntervalSeconds = 30
	}
	if c.TimeoutSeconds == 0 {
		c.TimeoutSeconds = 10
	}
	if c.Port < 1 || c.Port > 65535 || c.IntervalSeconds < 5 || c.IntervalSeconds > 86400 || c.TimeoutSeconds < 2 || c.TimeoutSeconds > 45 {
		return errors.New("port/interval/timeout out of range")
	}
	if !finite(c.PrimaryCapacity) || !finite(c.SecondaryCapacity) || c.PrimaryCapacity < 0 || c.SecondaryCapacity < 0 {
		return errors.New("invalid battery capacities")
	}
	switch c.Usage {
	case "grid":
		if c.ExternalPower || c.PrimaryCapacity != 0 || c.SecondaryCapacity != 0 {
			return errors.New("grid profile forbids PV/battery options")
		}
	case "pv":
		if c.PrimaryCapacity != 0 || c.SecondaryCapacity != 0 {
			return errors.New("PV profile forbids battery options")
		}
	case "battery":
		if c.ExternalPower {
			return errors.New("battery profile forbids external PV")
		}
		if c.SecondaryCapacity > 0 && (c.PrimaryCapacity <= 0 || !finite(c.PrimaryCapacity+c.SecondaryCapacity)) {
			return errors.New("dual battery requires both capacities")
		}
	default:
		return errors.New("supported profile grid, pv or battery only")
	}
	return nil
}
func groupKey(c rctConfig) string {
	b, _ := json.Marshal(c)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
func deviceNumber(c rctConfig, id string) string {
	h := sha256.Sum256([]byte("rct-power\x00" + c.Usage + "\x00" + id))
	return "rct-" + hex.EncodeToString(h[:12])
}
