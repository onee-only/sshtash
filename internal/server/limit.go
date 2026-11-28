// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package server

import (
	"net"
	"net/netip"
	"sync"

	"charm.land/log/v2"
	"charm.land/ssh"
)

// connLimit bounds how many connections are open at once: in all, and from
// each address. A connection over either is closed as it is accepted, before
// the handshake costs anything. A limit of zero is no limit.
type connLimit struct {
	max, perAddr int

	mu     sync.Mutex
	open   int
	byAddr map[netip.Addr]int
}

func newConnLimit(maxConns, perAddr int) *connLimit {
	return &connLimit{max: maxConns, perAddr: perAddr, byAddr: map[netip.Addr]int{}}
}

// accept counts conn in, returning it wrapped so that closing it counts it
// out; or returns nil, to have it closed, when it is over a limit. It is an
// ssh.ConnCallback.
func (l *connLimit) accept(_ ssh.Context, conn net.Conn) net.Conn {
	addr := remoteIP(conn.RemoteAddr())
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
func (l *connLimit) release(addr netip.Addr) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.open--
	if l.byAddr[addr]--; l.byAddr[addr] <= 0 {
		delete(l.byAddr, addr)
	}
}

// countedConn is a connection connLimit counts until it is closed.
type countedConn struct {
	net.Conn
	release func()
}

func (c *countedConn) Close() error {
	c.release()
	return c.Conn.Close()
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
