// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package conn keeps the server's connections: who may connect, and how
// many at once (Limit); how many sessions each may have, and for how long
// it may stay without one (Sessions); and who each client is, the admin or
// anonymous (Authenticate, Identify), as package access decides.
package conn
