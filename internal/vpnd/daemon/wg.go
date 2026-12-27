// SPDX-License-Identifier: Apache-2.0

// Package daemon is sfvd: it serves the udp seats of virtual apps with
// wireguard-go and asks sfcd (internal/vpnd) who may enter. It holds the
// operating private key and the wireguard devices, and knows nothing of
// users, apps' policy or networks: every decision is an answer of sfcd.
package daemon

import (
	"bufio"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun"
)

// Device is one wireguard device of a seat, as the manager needs it.
type Device interface {
	AddPeer(key string, address netip.Addr) error // key is base64
	RemovePeer(key string) error
	// SetPrivate swaps the device's private key. wireguard-go expires every
	// session made with the old one: there is no overlap.
	SetPrivate(key [32]byte) error
	// Peers lists the peers with the time of their last handshake (zero when
	// there was none yet).
	Peers() (map[string]time.Time, error)
	Close() error
}

// OpenFunc opens the device of a seat. onUnknown is told of a handshake
// initiation that claims a key that is no peer; the claim is not proven (the
// key is public), so the caller trusts a peer only once Peers shows a
// handshake. It must not block.
type OpenFunc func(port uint16, private [32]byte, onUnknown func(key, endpoint string)) (Device, error)

// OpenWG opens wireguard-go over the given TUN device and bind.
func OpenWG(t tun.Device, bind conn.Bind, name string) OpenFunc {
	return func(port uint16, private [32]byte, onUnknown func(key, endpoint string)) (Device, error) {
		l := device.NewLogger(device.LogLevelError, "sfvd "+name+": ")
		d := device.NewDevice(t, bind, l)
		d.SetUnknownPeerHook(func(pk device.NoisePublicKey, endpoint string) {
			onUnknown(base64.StdEncoding.EncodeToString(pk[:]), endpoint)
		})
		cfg := fmt.Sprintf("private_key=%s\nlisten_port=%d\n", hex.EncodeToString(private[:]), port)
		if err := d.IpcSet(cfg); err != nil {
			d.Close()
			return nil, err
		}
		if err := d.Up(); err != nil {
			d.Close()
			return nil, err
		}
		return &wgDevice{d: d}, nil
	}
}

type wgDevice struct{ d *device.Device }

func hexKey(b64 string) (string, error) {
	k, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(k) != 32 {
		return "", errors.New("a client key is 32 bytes in base64")
	}
	return hex.EncodeToString(k), nil
}

func (w *wgDevice) AddPeer(key string, address netip.Addr) error {
	h, err := hexKey(key)
	if err != nil {
		return err
	}
	return w.d.IpcSet(fmt.Sprintf("public_key=%s\nreplace_allowed_ips=true\nallowed_ip=%s\n", h, netip.PrefixFrom(address, address.BitLen())))
}

func (w *wgDevice) SetPrivate(key [32]byte) error {
	return w.d.IpcSet("private_key=" + hex.EncodeToString(key[:]) + "\n")
}

func (w *wgDevice) RemovePeer(key string) error {
	h, err := hexKey(key)
	if err != nil {
		return err
	}
	return w.d.IpcSet(fmt.Sprintf("public_key=%s\nremove=true\n", h))
}

func (w *wgDevice) Peers() (map[string]time.Time, error) {
	text, err := w.d.IpcGet()
	if err != nil {
		return nil, err
	}
	out := map[string]time.Time{}
	var cur string
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		k, v, _ := strings.Cut(sc.Text(), "=")
		switch k {
		case "public_key":
			raw, err := hex.DecodeString(v)
			if err != nil {
				return nil, err
			}
			cur = base64.StdEncoding.EncodeToString(raw)
			out[cur] = time.Time{}
		case "last_handshake_time_sec":
			if s, err := strconv.ParseInt(v, 10, 64); err == nil && s > 0 && cur != "" {
				out[cur] = time.Unix(s, 0)
			}
		}
	}
	return out, sc.Err()
}

func (w *wgDevice) Close() error { w.d.Close(); return nil }
