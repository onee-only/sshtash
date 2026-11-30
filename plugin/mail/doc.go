// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package mail registers the mail plugin, built with the tag plugin_mail
// (or plugin_all): a public repository's issues and patches, mailed to it
// as GitHub's issues are opened, or as git send-email sends patches, and
// numbered #1, #2, … in one sequence, on its Issues and Patches tabs. What
// a repository takes by mail, beyond replies to its threads, the admin says
// on its Manage tab: nothing new, as it is at first; issues; or issues and
// patches. A
// patch is shown against the branch it is for, applied in memory, and
// what does not apply said.
//
// The mail is taken, kept and mailed on by the plugin's daemon,
// sshtash-mail (plugin/mail/cmd/sshtash-mail), which sshtash asks over a
// socket. See sshtash.example.toml, and plugin/mail/sshtash-mail.example.toml
// for the daemon's own configuration.
package mail
