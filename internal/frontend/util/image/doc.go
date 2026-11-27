// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package image is to show image files (PNG, JPEG, GIF and WebP) in the file
// view. It is not written yet: too few terminals can show them the way it
// needs. This records what was decided and why, so the work can start from
// here once they can.
//
// # Protocol
//
// Only the kitty graphics protocol, through Unicode placeholders. The server
// sends an image once, as base64 PNG in APC escapes over the session
// (a=t,f=100,q=2, in 4 KiB chunks; over SSH only direct transmission works,
// not files or shared memory), with a virtual placement of c columns by r
// rows (a=p,U=1). The view then draws U+10EEEE in each cell, its row and
// column in combining diacritics and the image id in its foreground color
// (24 bits in true color, else a 256-color index, so ids 1 to 255). To the
// renderer that is text: the placeholders survive ultraviolet's cell buffer
// unchanged (checked), so scrolling and redraws never resend the image, and
// a resize only resends the placement. The terminal decodes, scales and
// draws.
//
// Placing an image directly (a=T without U=1), sixel and iTerm2's inline
// images were turned down: they draw at absolute screen positions the
// renderer cannot see, so they linger or tear when the screen changes.
// Half-block glyphs, which every terminal shows, were too.
//
// Ordering matters: placeholders that reach the terminal before the image
// show nothing, and a frame that has not changed is not redrawn. Send the
// image with tea.Raw in a tea.Sequence that then delivers a ready message,
// and draw the placeholders only after it. Delete the image (a=d,d=I) when
// the view leaves it; terminals keep images within a quota (kitty 320 MB,
// libghostty-vt 10 MB by default) and evict the oldest past it.
//
// # Detection
//
// Trust only the feature query: a=q,i=<id>,e=T,U=1, sent with the hello
// screen's probes before the DA1 sentinel. The terminal can show
// placeholders only if its reply carries U=1 (kitty.Options.VirtualPlacement
// in the uv.KittyGraphicsEvent; the parser skips the e key). A plain a=q
// reply is not enough: WezTerm, Warp, Konsole and VS Code answer it but have
// no placeholders, and would show the placeholder characters as text. tmux
// answers neither query unless passthrough is on, so it falls out as
// unsupported.
//
// The hello screen keeps its probe results to itself today, and the root
// model passes only the background to a detail screen. The answer, and the
// cell size in pixels (ansi.WindowOp(16), a uv.CellSizeEvent; 8x16 when
// unanswered), need to become session state handed to the detail screen,
// and updated there if they arrive after it opens.
//
// # Preparing an image
//
// Decode, scale down to the cells it is drawn in times the cell size, and
// encode as PNG at the default compression. A PNG that already fits is sent
// as it is. Images are never scaled up; the terminal does that. Scale by
// halving with a 2x2 average, then ApproxBiLinear: BiLinear and CatmullRom
// allocate some 120 MB more for a 12 MP source. Run in a work slot, checking
// ctx between steps.
//
// There is no cache. The result depends on the terminal and cell size of
// each session, so a shared cache would rarely hit, and a resize needs only a
// new placement.
//
// Limits: files over 10 MiB and images over 24 megapixels are not decoded
// (the size comes from image.DecodeConfig, in microseconds; a small PNG can
// decode to gigabytes). Animated images are not shown: GIFs with more than
// one frame, counted from their blocks, and WebPs with the animation flag in
// VP8X, which golang.org/x/image/webp cannot decode anyway. The bar shows
// the format, dimensions and size, and the body why an image is not shown.
//
// Measured on one core of an Apple M-series (aarch64), Go stdlib and
// golang.org/x/image v0.48.0, with noisy, hard to compress pictures:
//
//	decode    1920x1080: JPEG 50 ms, PNG 52-105 ms, WebP 123 ms
//	          4000x3000: JPEG 257 ms (36 MB), WebP 377 ms, PNG 537 ms (53 MB)
//	scale     4000x3000 to 1200x900, ApproxBiLinear: 13-23 ms
//	encode    1200x900 PNG: default 117-144 ms, 1.6-2.0 MB
//
// A 12 MP JPEG takes about 0.4 s in all. The cost that matters is the bytes
// sent: a picture of 2 MB is 2.7 MB in base64, so size to the cells drawn,
// not to the terminal.
//
// # Support, as of 2026-11
//
// The e query came in kitty 0.50.0 (2026-11-03), so only kitty 0.50 and
// later pass it. Ghostty has placeholders but not the query
// (ghostty-org/ghostty#14843, open). Contour adds both in 0.9, unreleased.
// WezTerm (wezterm/wezterm#7924), Warp (warpdotdev/warp#6210) and xterm.js,
// so VS Code (xtermjs/xterm.js#5711), have no placeholders yet; Konsole has
// none either. iTerm2's support is unclear and it may not answer the query.
//
// Revisit when Ghostty ships the query.
package image
