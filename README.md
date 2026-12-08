# sshtash

A personal git forge over SSH.

## Testing it locally

### Prerequisites

- Go 1.27 or later
- make
- An SSH client and git, to connect

### Running

```sh
make serve
```

This builds `bin/sshtash` and serves it on `localhost:23234`, with the
development configuration, [`tests/sshtash.dev.toml`](tests/sshtash.dev.toml).
The host key and the data are kept under `.temp/`, and whoever connects from
loopback is the admin: no key needs setting up.

Then, from another terminal:

```sh
ssh -p 23234 localhost                          # the terminal UI
git clone ssh://localhost:23234/<repo>.git      # a repository
git push ssh://localhost:23234/<repo>.git main
```

Create a repository in the terminal UI first, to push to it.

To build plugins in, name them, or all of them:

```sh
make serve PLUGINS=all
```

The mail plugin needs its daemon too, run from another terminal:

```sh
make -C internal/plugin/mail serve
```

## Plugins

A plugin is in the binary if it was built with it (`make build PLUGINS="<name>
..."`, or `PLUGINS=all`), and runs if the configuration has a
`[plugins.<name>]` table for it.

| Plugin   | Description |
|----------|-------------|
| `mirror` | Mirrors a repository from a remote, or to remotes, over HTTPS or SSH. |
| `mail`   | Takes issues and patches for a repository by mail. **Unstable.** |

## License

Copyright (C) 2026 oneee

This program is free software: you can redistribute it and/or modify it under
the terms of the GNU Affero General Public License as published by the Free
Software Foundation, either version 3 of the License, or (at your option) any
later version.

This program is distributed in the hope that it will be useful, but WITHOUT ANY
WARRANTY; without even the implied warranty of MERCHANTABILITY or FITNESS FOR A
PARTICULAR PURPOSE. See the GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License along
with this program. If not, see <https://www.gnu.org/licenses/>.

The full license text is available in the [LICENSE](LICENSE) file.
