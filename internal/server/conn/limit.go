// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package conn

import (
	"net"
	"net/netip"
	"sync"

	"charm.land/log/v2"
	"charm.land/ssh"

	"github.com/onee-only/sshtash/internal/server/conn/access"
)

// Limit bounds how many connections are open at once: in all, and from
// each address. A connection over either is closed as it is accepted, before
// the handshake costs anything. A limit of zero is no limit.
//
// An IPv6 address is counted with the rest of its /64, which one client
// commonly has the whole of. The admin's addresses are not counted at all:
// however many connections others hold, the admin gets in.
type Limit struct {
	max, perAddr int
	admin        *access.Policy

	mu     sync.Mutex
	open   int
	byAddr map[netip.Prefix]int
}

// NewLimit is a Limit of maxConns connections in all, and perAddr from
// each address, the admin's addresses not counted.
func NewLimit(maxConns, perAddr int, admin *access.Policy) *Limit {
	return &Limit{max: maxConns, perAddr: perAddr, admin: admin, byAddr: map[netip.Prefix]int{}}
}

// Accept counts conn in, returning it wrapped so that closing it counts it
// out; or returns nil, to have it closed, when it is over a limit. It is an
// ssh.ConnCallback.
func (l *Limit) Accept(_ ssh.Context, conn net.Conn) net.Conn {
	ip := remoteIP(conn.RemoteAddr())
	if l.admin.AdminAddr(ip) {
		return conn
	}
	addr := addrGroup(ip)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.max > 0 && l.open >= l.max {
		log.Warn("connection refused: too many connections", "remote", conn.RemoteAddr(), "max", l.max)
		return nil
	}
	if l.perAddr > 0 && l.byAddr[addr] >= l.perAddr {
		log.Warn("connection refused: too many connections from its address", "remote", conn.RemoteAddr(), "max", l.perAddr)
		return nil
	}
	l.open++
	l.byAddr[addr]++
	return &countedConn{Conn: conn, release: sync.OnceFunc(func() { l.release(addr) })}
}

// release counts out a connection from addr.
func (l *Limit) release(addr netip.Prefix) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.open--
	if l.byAddr[addr]--; l.byAddr[addr] <= 0 {
		delete(l.byAddr, addr)
	}
}

// countedConn is a connection Limit counts until it is closed.
type countedConn struct {
	net.Conn
	release func()
}

func (c *countedConn) Close() error {
	c.release()
	return c.Conn.Close()
}

// addrGroup is what ip is counted as: an IPv4 address as itself, an IPv6
// one as its /64.
func addrGroup(ip netip.Addr) netip.Prefix {
	bits := ip.BitLen()
	if ip.Is6() {
		bits = 64
	}
	p, err := ip.Prefix(bits)
	if err != nil {
		return netip.Prefix{} // not an IP address: all such count as one
	}
	return p
}

// remoteIP is the IP address addr is from, an IPv4 one as itself rather than
// mapped into IPv6; the zero Addr if it is not an IP address.
func remoteIP(addr net.Addr) netip.Addr {
	if tcp, ok := addr.(*net.TCPAddr); ok {
		ip, _ := netip.AddrFromSlice(tcp.IP)
		return ip.Unmap()
	}
	ap, err := netip.ParseAddrPort(addr.String())
	if err != nil {
		return netip.Addr{}
	}
	return ap.Addr().Unmap()
}
