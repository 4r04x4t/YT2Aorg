# ADR-0023: Network routes for downloads

- Status: Proposed; everything but free public proxies is built (commits 1 to 13 of [the order](#order-of-commits)). The owner has to confirm [some points](#for-the-owner-to-confirm)
- Date: 2026-12-25
- Plan decisions: D24, D25, D32, D33
- Replaces the proxy pool of [ADR-0009](0009-proxies-and-cookie-sessions.md). Its cookie sessions are
  [ADR-0018](0018-login-sessions-and-access.md) and do not change.

## Context

YouTube's bot check stops the owner's server, because it judges the address of the server. The program knows one
`proxy`. The owner wants proxies, WireGuard, OpenVPN and, if he asks for it, free public proxies.

He reaches the server by SSH, and uploads run beside the downloads. So nothing may change the routes, the DNS or the
firewall of the machine, and a route that is down must not turn into a direct connection unnoticed.

What the code did before:

- `cfg.Proxy` is copied into `domain.FetchOptions` in seven places of `internal/wire`. `ytdlp/session.go` writes it to a
  private file for yt-dlp; `ytdlp/live_feed.go` and `wire/proxy.go` (feeds, chat, avatars) build HTTP clients of their own.
- `urlcheck` resolves the names of unknown sites on the machine and asks them directly, whatever `proxy` says.
- A pause after a bot check belongs to a site (`site_cooldowns`), not to a site and an address.
- `ports.BotCheckRecovery` and the table `proxies` of migration 5 are unused.

Facts that shape the design. *Tried* means tried for this record, see [What was tried](#what-was-tried).

| Fact | Source |
|---|---|
| ffmpeg uses `http_proxy` only when it begins with `http://`. With another kind, or none, it connects **directly**, including its own DNS lookup | `libavformat/http.c`, `tls.c`; yt-dlp 2026.12.12 `downloader/external.py`; tried with a recording DNS and site: `socks5://` given to ffmpeg by yt-dlp produced a DNS query and a direct connection from the test machine |
| yt-dlp's own requests resolve through the proxy for both `socks5://` and `socks5h://`: its proxy map rewrites `socks5` to `socks5h` before use | yt-dlp `utils/networking.py` `clean_proxies`; tried, corrected from an earlier version of this record that said `socks5://` leaked here |
| ffmpeg's `tls_verify` option (peer certificate check) defaults to **off** in every release up to 8.1, and to on only since 9.0. Even an explicit `-tls_verify 1` on the command line does not reach HLS segment connections opened by the demuxer, only the first one | `libavformat/tls.h` in tags n4.4 to n9.0; tried: a site that swapped in a self-signed certificate after the playlist was still fetched to completion, exit 0, by an ffmpeg 7 build with `-tls_verify 1` set |
| `rtmp`, `rtmpe`, `rtsp`, `mms` and `ws` formats never use a proxy: `rtmpdump` has no proxy option at all, and the others are not reached through `http_proxy` in ffmpeg either | `downloader/rtmp.py`, `downloader/external.py`; tried: a direct connection for all of them regardless of `--proxy` |
| `route-nopull` still lets the server set the address of the tunnel device | `openvpn(8)` |
| An address with a short prefix brings a route for half of the Internet with it (`198.18.0.2/1` adds `128.0.0.0/1`) | tried |
| OpenVPN 2.7 runs a `--dns-updown` script of its own by default, which changes the DNS of the machine | `openvpn(8)`, its changes file |
| With `--management-client`, OpenVPN ends when the management connection is lost | `openvpn(8)`, tried |
| A socket can be bound to a device without rights since Linux 5.7, unless it is bound already | `net/core/sock.c` of v5.7, tried |
| Reverse path filtering in strict mode (`rp_filter` 1) drops the answers from such a tunnel. The higher value of `all` and the device counts, and loose (2) is higher than strict | kernel `ip-sysctl`, tried |
| Google Colab forbids "connecting to remote proxies" on all managed runtimes | [FAQ](https://research.google.com/colaboratory/faq.html), read 2026-12-25 |

## Decision

### Words

- A **route** is a named way to a video site: `direct`, or one of the kinds `proxy`, `wireguard`, `openvpn`, or the one
  route `public`, which stands for all free proxies together.
- The **order** is the owner's list of routes that downloads may use. The first one that is usable counts. There is no
  rotation: routes are for reaching a site, not for asking it more often.
- A **pass** is the permission for one use of one route. Without a pass there is no address to connect to.
- A route **rests** for a site after a bot check. It is **down** when it carries nothing. It is **off** when an
  administrator switched it off. It is **broken** when its settings, files or rights do not suffice.

### Domain and ports

The package `internal/core/route` decides and connects nothing by itself, except directly:

```go
type Kind string      // direct, proxy, wireguard, openvpn, public
type Purpose string   // ForSite (a video site), ForCheck (the test of a route)

type Use struct {
    Purpose Purpose
    Site    string // links.Site of the address
    Login   bool   // cookies, a login, a password or a key goes along
    Plain   bool   // http without TLS
}

func Allowed(kind Kind, use Use) error // the whole policy, a pure function

func (g *Gate) Enter(ctx context.Context, ticket *domain.RouteTicket, use Use) (*Pass, error) // one run of a program
func (g *Gate) Transport(opts TransportOptions) http.RoundTripper                          // the program's own requests
func (g *Gate) AfterBotCheck(ctx context.Context, ticket *domain.RouteTicket, site string) (until time.Time, free bool)

func (p *Pass) Proxy() string        // http://<random>:<random>@127.0.0.1:<port>, or "" for direct
func (p *Pass) End(outcome error) error // gives the pass back; see below
```

`Pass` has only unexported fields, so no other package can make one. `domain.RouteTicket` only remembers the name of a
route, for a whole video, and permits nothing: `Enter` asks the policy every time. (The first version of this record had
an unforgeable `Choice` for that; it protected nothing more and could not change when a login became necessary.)

`End` says what an outcome means: a bot check makes the route rest for the site; a failure while the route broke becomes
`ErrRouteDown` and blames no site; a run that got no connection to its site through a route that works puts this route
behind the others for that site for ten minutes.

Ports in `internal/core/ports/routes.go`: `RouteRuntime` (`Ready`, `Dial`, `Plain`, `State`, `Close`), implemented once per
kind; `RouteFront`, the loopback proxy; `RouteStore` for rests and switches in the job database.

Adapters, each in a package of its own: `routefront` (the loopback proxy), `routeproxy` (http, https, socks5, socks5h),
`routewg` (WireGuard) with `userstack` (its TCP/IP) and `tunneldns` (names looked up in a tunnel), `routeshare` (one tunnel for
several processes), `routeovpn` (OpenVPN) and `tunnelroute` (what both VPNs have in common); planned `routepublic` (lists and ranking).

### One enforcement point

`route.Allowed` decides, and only the `Gate` calls it and gives out passes:

| Purpose and content | direct | proxy, wireguard, openvpn | public |
|---|---|---|---|
| site, without a login, https | yes | yes | yes |
| site, without a login, http | yes | yes | **no** |
| site, with a login | yes | yes | **no** |
| test of a route | yes | yes | yes, never with a login |
| anything else: archive.org, Telegram, web interface, updates | not asked | **no** | **no** |

- `Purpose` has no value for uploads and the other services. They keep their own HTTP clients, which do not know the gate.
  They also keep following `HTTPS_PROXY` of the environment, as now; that is no route.
  There is no setting that sends them through a route. If one is ever wanted, it is a new purpose, a line in this table and
  a setting of its own; `public` stays forbidden for it.
- **Callers do not say whether a login goes along.** `ytdlp.Runner` works it out where it writes the cookies file, from
  the same condition, and from a user name in the address. HTTP clients get `Gate.Transport`; it looks at each request
  for `Cookie`, `Authorization` and a user name in the address.
- Every pass has its own random user name and password at the loopback proxy, which knows the use behind it. A pass that was
  given back opens nothing. For `public` the loopback proxy also refuses everything but `CONNECT` to port 443.
- `yt-dlp` never gets `--no-check-certificates`, and no `tls.Config` in the route packages sets `InsecureSkipVerify`. TLS
  goes from yt-dlp, ffmpeg or Go to the site itself; the loopback proxy only passes bytes on.
- An architecture test (`internal/core/route/architecture_test.go`) reads the source. It fails when a package outside a short
  list creates an `http.Transport`, `net.Dialer` or `http.Client`, uses the default ones or looks up a name, when something
  outside `internal/core/route` calls `Allowed`, and when `InsecureSkipVerify` or `--no-check-certificates` appears anywhere.
- The programs that the server starts inherit no proxy variable: `internal/childenv` passes on an allow list. That matters,
  because ffmpeg and curl would obey `no_proxy` and leave the route.

### How a request gets its route

All kinds except `direct` end in one loopback HTTP proxy on `127.0.0.1` with a random port. That is the one form that
yt-dlp, ffmpeg and Go all understand, and it closes two of the leaks of the table above: ffmpeg always sees `http://`,
and names always reach the loopback proxy unresolved. A proxy gets the name and resolves it itself; for the tunnels
the program resolves it through the tunnel. The program's own Go clients dial the route directly and need no front. It does not help formats that ffmpeg and rtmpdump cannot send through any
proxy at all, or a certificate check that ffmpeg itself skips: those are closed in
[ffmpeg and certificate checks](#ffmpeg-and-certificate-checks) below. The front refuses names and addresses of this
machine and of private networks, also after resolving, so that a site cannot send yt-dlp to the server's own services.

| Who asks | How it gets the route |
|---|---|
| yt-dlp: links, probe, download, comments, chat replay | `runSession` enters the gate and writes the pass address to the private config file, as it does with `proxy` now |
| ffmpeg started by yt-dlp | yt-dlp puts the same address into `http_proxy`, so it always sees `http://` and the leak above does not apply. With a login HLS stays in yt-dlp, as now. See [ffmpeg and certificate checks](#ffmpeg-and-certificate-checks) for `public` |
| ffmpeg of the live recorder | works on local input only and gets nothing |
| live media through yt-dlp | one pass for the life of the process |
| live feed of Twitch (`live_feed.go`) | `Gate.Transport` with the ticket of the recording |
| chat of Twitch, avatars, channel feeds | `Gate.Transport`, chosen per request; no proxy from the environment |
| `urlcheck` | with a tunnel it resolves and asks through the tunnel. With a proxy it checks written addresses and asks through the proxy. What a name leads to is known to the proxy only: one that runs on the server itself, such as `ssh -D`, can be led to services there by a hostile name, as with `proxy` before |

The names of the proxy and of the VPN server themselves are resolved by the machine, because nothing else exists before
the route. That tells its DNS server which VPN is used, and nothing about videos.

#### ffmpeg and certificate checks

The loopback front only passes bytes on; the certificate of the site itself is checked by whatever opens the
connection. When that is ffmpeg, the check can be missing: `tls_verify` is off by default before ffmpeg 9.0, and
even forced on it does not cover HLS segments, only the first request ([tried](#what-was-tried)). A route other than
direct is therefore never strictly safer than going direct unless ffmpeg stays out of the network path for it:

- Every route except `direct` takes only formats with a protocol from an allow list (`http`, `https`, HLS, DASH and a few that
  yt-dlp fetches itself): neither rtmpdump nor ffmpeg can be pointed at a proxy for `rtmp`, `rtsp`, `mms` or websockets,
  so they would leave the route unnoticed, and nobody knows what a protocol of tomorrow does. The filter stands behind
  the whole selector, `(bv*+ba/b)[protocol~="…"]`. When nothing is left, the job says `route_not_allowed`.
- `public` additionally forces `m3u8:native`, so HLS always stays in yt-dlp's own, always-verified client. A format
  that yt-dlp itself forces onto ffmpeg regardless of that setting — live HLS of a running broadcast — is not offered
  on `public`; it fails with `route_not_allowed`, the same as a login. This is the only way to keep requirement 5
  ("certificate checks can never be switched off") true for a tool that does not check them by default.
- For `proxy`, `wireguard` and `openvpn` this is a known, documented gap, not a new restriction: the owner's own
  provider or peer is trusted enough that this was not judged worth removing HLS and live support for. The guide
  names it next to the two existing weaknesses of plain `proxy`, and recommends ffmpeg 9.0 or newer.

**One video, one route.** Media addresses are often bound to the address that asked for them. The first request of a video
therefore chooses, and the ticket travels in `FetchOptions.Route` (`json:"-"`) until the last byte. When a login becomes
necessary and the route may not carry one, the gate chooses again; the visit begins with a new probe in any case. A
recording may change its route whenever it asks for new media addresses, and rather stays on a route that rests than to
lose what is broadcast now. If the route goes down in the middle, the call fails and the next attempt chooses
again; a finished file on the disk is kept, as today.

### Order, rest and moderate use

- The gate takes the first route of the order that is allowed for the use, not off, not broken, not down and not resting for
  the site. `direct` takes part only when it is in the order.
- A bot check rests the pair of route and site. The length follows the present rule (`siteRest`, doubled for every bot check
  in a row). The present answer with a stored login comes first and does not change.
- If another route is free, the job goes back to the queue without a pause of the site, uses up no attempt, and is taken up
  again after the ordinary pause between two videos. Each route is asked at most once per rest, so this ends by itself.
  `archive`, and the listing of a channel, do the same within their run. A look-up of an interface only reports the bot
  check; the next one takes the next route.
- A free route may still not carry the video, for example a stranger's proxy a login. Then the job alone waits until the
  first rest of a route that may carry it ends.
- If no route is free, the site pauses as today, until the first rest ends. Interfaces, notices and `jobs run` keep working
  with `site_cooldowns`; whoever is about to pause a site asks `Gate.AfterBotCheck` first. If one route rests and the others
  are down, that counts as a rest: a route that recovers earlier is used only after it.
- `SitePacer`, `ytdlp.Pace`, `sleep_requests`, `sleep_min`, `sleep_max` and the thread limits stay keyed by site alone. Two
  routes together send no more requests than one. A test fails if a route name gets into these keys.
- `public` rests as a whole. After a bot check on one free proxy the program does not try the next hundred.

### Failing closed

| What happens | What the program does |
|---|---|
| No allowed route is up | `domain.ErrRouteDown`, kind `route_down`. The queue is held like for a missing cookies file: no attempt used up, one try a minute, the reason names every route and its trouble. Uploads go on, and so do videos that are on the disk already |
| A route goes down in the middle | its connections fail, and the loopback proxy answers new ones with 502. Nothing looks for another way |
| Only routes are left that may not carry a login | kind `route_not_allowed`; the job waits for its owner |
| The route recovers | the hold ends with the first video that starts, as with other holds |
| `archive` and `jobs run` | end with the reason, as for a missing cookies file; `jobs run` with `route_down` as stop reason |
| Settings are wrong: unknown name, unusable value | config error, nothing starts |
| A file is missing, or others can read it, or rights are missing | the route is broken with the exact reason; the next one in the order is used. `check` and the routes pages show it; the setup page does not, because a route is no part of the setup |
| All routes are switched off | downloads wait. It never means direct |

### Life of a route

One gate per process owns the runtimes. There is no keeper beside it: `Ready` starts a route when somebody wants to use it,
and answers at once while its state is known. States: `unused`, `up`, `down`, `broken`, `off`. A route that is down is left
alone for 5 s, doubled up to 5 min, with jitter. A proxy that does not answer, or refuses the login, is down at once; three
failures in a row to *different* targets also make it down, so that one dead site does not. A connection to the proxy
within the last minute proves that it is up. Tunnels report their own state. Idle routes send no test requests.

**One tunnel, several processes.** `jobs add` runs beside `serve`, and two programs with the same WireGuard key push each
other off the server. The first process takes a lock per route (`filelock`) in `routes/` below the data directory, mode `0700`,
opens one more visit at its loopback proxy and writes the address of that, with its random password, into a `0600` file there.
Others reach the tunnel through it with the HTTP proxy client that exists already; at a reserved name the owner tells how the
tunnel does, so that they show the true reason. When the owner is gone, the lock is free and the next one takes over. `serve`
takes the locks at its start, without opening the tunnels: a command beside it may lack the right that OpenVPN needs.

The first version of this record had a unix socket and let the gate of the owner decide. A socket path may have only 104 to
108 bytes, which a data directory can exceed, and it would have needed a protocol of its own. Each program asks its own gate
instead: it is the same code with the same policy, all of them run as the same user, and only tunnels are shared, which may
carry everything that the policy allows at all. `public` must never be shared this way. A lock knows only the data directory:
the same file on two computers, or in two data directories, still fights with itself.

### Proxies

Schemes `http`, `https`, `socks5`, `socks5h`. In a route `socks5` means the same as `socks5h`: the proxy resolves the names.
The certificate of an `https` proxy is checked. User name and password come from `login_file`; an address with a password is
refused, with the hint where to put it. SOCKS comes from `golang.org/x/net/proxy`; `CONNECT` is written here.

### WireGuard

`golang.zx2c4.com/wireguard` (version of 2026-10-24) runs in the program, without a device, rights or a change to the machine.
It is the implementation of the WireGuard project, MIT licensed, and builds without cgo for every target of
`.goreleaser.yaml`. The fork of Tailscale is newer but follows the needs of that product. The TCP/IP behind it is gVisor's
(Apache 2.0) at the version that wireguard-go names, because its interfaces change.

**Not `tun/netstack` of the library.** Its device closes a channel while the stack may still send into it. A test that closed it
under traffic ended with `panic: send on closed channel`, in a goroutine that nobody can guard, so one lost VPN would end the
server with all its recordings. `userstack` is a small device over the same gVisor stack that ends without this. It also
switches on the growing receive window, which is off by default, tells when a packet leaves, and lets TCP ask after 30 s of
silence.

**A wrapped socket.** For its own kind of socket the library opens a netlink socket, to learn of changes in the network of the
machine. The shipped unit forbids that (`RestrictAddressFamilies`), and WireGuard then does not start. It does not try with a
socket that is wrapped, and the unit stays as strict as it is. After a change of the network the next handshake finds the way.

- It reads a normal `wg-quick` file. Used: `PrivateKey`, `Address`, `DNS`, `MTU`, `PublicKey`, `PresharedKey`, `AllowedIPs`,
  `Endpoint`, `PersistentKeepalive`. Without `MTU` it is 1420.
- `PreUp`, `PostUp`, `PreDown`, `PostDown`, `Table`, `FwMark`, `SaveConfig` and `ListenPort` have no effect. The log of `serve` says so
  once per start, and `routes`, the web page and the bot always, by name and never with their content. A fixed port gains a
  client nothing and may be taken. Any other key is an error, shown with the number of its line.
- Of several peers only those are asked that lead to the Internet or to the DNS server. When none leads to the Internet, the
  route is broken and says that `AllowedIPs` is too narrow.
- DNS servers count only when the tunnel reaches them. `dns` in `config.yaml` replaces those of the file. When none is left the
  route is broken: the program never falls back to the DNS of the machine. The resolver of Go is not used, because it reads the
  hosts file and the search domains of the machine.
- IPv4 comes first and IPv6 when there is no IPv4 or it does not answer. A fixed order keeps the visible address the same, to
  which media addresses are bound. What a name leads to must be on the public Internet, so that no site leads yt-dlp into the
  network of the VPN.
- It is up after a handshake, for which the server has 15 s. It is down when nothing at all came back for 25 s after a packet was
  sent: WireGuard answers everything within 10 s, if only with an empty packet, and tries two new handshakes in the rest of
  the time. Silence without a question means nothing, so an idle tunnel stays up. (The first version counted the age of the
  last handshake, which says nothing while no data flows.) Then all connections are closed, since nothing else would tell them.
- A program that only waits or reads asks nothing, so the loss of the server would go unnoticed: a test with ffmpeg hung for two
  minutes, and without the limit for headers it would have for ever. So the order of packets is noted at the socket itself, not
  with the counters of the library, and TCP probes a connection that is silent for 30 s. The loss is noticed after 55 s at most.
- WireGuard gives no reason. A server that is gone, a wrong key and an ended subscription look the same, and the text says that.
- Three different sites in a row that cannot be reached make it `down` as with a proxy, with the DNS server as reason when that is
  silent. A name that does not exist does not count.
- The log of the library is discarded: it names keys and servers. Its configuration errors are replaced, as they could quote
  the file.
- The VPN server is looked up again for every start. When it has several addresses, a failed start is followed by the next one.
- Nothing listens in the tunnel, so the network of the VPN reaches no service of the machine.

### OpenVPN

Linux only for now; elsewhere the route is broken and says so. Needed: `openvpn` 2.5 or newer, `/dev/net/tun`,
`CAP_NET_ADMIN`, Linux 5.7. Each is checked by itself before openvpn starts, and has a message of its own. The owner may
repair it at any time, so it is looked at again after the ordinary pauses.

**The profile is never given to openvpn.** A parser reads it against an allow list and writes new text from what it understood.
openvpn reads that from its standard input (`--config /dev/stdin`), so no copy of the keys lies on the disk. (The first version of
this record wrote a file, which a crash would have left behind.) The lists are in `routeovpn/profile.go`:

- *Passed on*, each with the form that its values must have: the servers and `<connection>`, certificates and keys, ciphers, checks
  of the server, limits of time and size. Everything is written again in quotes.
- *Files* that the profile names are read by the program, inside the folder of the profile only, also through links. Those with a key
  must be closed to others. Only the lines from `-----BEGIN` to `-----END` go on: a line such as `</ca>` in a file could otherwise
  smuggle settings past the lists.
- *Decided by the program*, without a word: `dev`, `nobind`, `persist-tun`, `resolv-retry`, `connect-retry`, `verb` and the like.
- *Without effect*, shown to the owner like `PostUp` of WireGuard: `route`, `redirect-gateway`, `dhcp-option`, `dns`, `setenv`, `user`,
  `pull-filter` and the like. `dhcp-option DNS` and `dns server` are used as addresses for the resolver of the route.
- *Refused with the line and the reason `profile_forbidden`*: scripts, `plugin`, `script-security`, `management*`, `config`, `iproute`,
  `pkcs11-*`, `engine`, `providers`, `log`, `cd`, `dev-node` and the like. Some providers put `up` and `down` scripts into their files;
  the owner deletes these lines.
- *Everything else* refuses the file with its line. `comp-lzo no` and `compress stub` are taken, because old servers need this form
  of packets; real compression is refused.

The program adds `--script-security 0 --ifconfig-noexec --route-noexec --route-nopull --allow-compression no --auth-nocache
--auth-retry none --management <socket> unix --management-client --management-hold --management-query-passwords`, since 2.6
`--disable-dco` and since 2.7 `--dns-updown disable`. They come after the file and win over it. Level 0 instead of 1 works, because
openvpn has nothing left to call. No secret and no text of the profile is in the arguments. User name and password go over the management connection. The
program listens there itself, in a `0700` directory that is deleted as soon as openvpn has connected. If the program dies, even by `SIGKILL`,
OpenVPN ends too.

**`--ifconfig-noexec` is not optional.** `route-nopull` lets the server choose address *and* prefix, and the kernel adds a route for the
prefix. A bad server could so take over half of the Internet of the machine. The program takes only the IPv4 address from the
`CONNECTED` state and sets it as `/32`.

**The address alone can do harm**, which the first version of this record did not see: the kernel keeps packets to an address of its
own, whoever they are meant for. A server that gives out the address of archive.org, of the gateway or of the DNS server would cut
it off. So only private and shared (`100.64.0.0/10`) addresses are taken, and none that the machine has, to which it has a route
besides the default one, or that it asks for names. A VPN that gives out public addresses cannot be used; WireGuard can.

- The sockets of the loopback proxy are bound to the device (`SO_BINDTODEVICE`), which needs no route. IPv4 only: for IPv6 the kernel
  wants a route. When the device goes away, bound sockets fail and do not use another one.
- DNS: `dns` of the route, then the profile, then what the server pushed (it stands in the log line `PUSH_REPLY`, although it is not
  applied). Only addresses are taken, and not the own one of the tunnel: there the resolver of the machine might answer. None: the route is broken.
- **`rp_filter`** needs nothing from the owner. The kernel counts the higher value of the machine and the device, and 2 (loose) is higher than 1
  (strict). The program sets it for its own device, by netlink like the address, because `ProtectKernelTunables` makes `/proc/sys` read-only.
  Everything else on the machine stays strict. (The first version called the route broken.) Loose still wants some route to the
  sender, which the default route is.
- **Forwarding** is switched off for the device in the same way. On a machine with containers the VPN server could otherwise send packets on
  into their networks.
- **IPv6 router advertisements.** `route-noexec` and `route-nopull` only stop OpenVPN's own routing; once the program
  brings the device up itself, the kernel's normal IPv6 autoconfiguration still applies to it, and a server that sends
  one router advertisement on the tunnel gives the whole machine a default IPv6 route through the VPN ([tried](#what-was-tried)).
  Before the device comes up, its MTU is set to 1279, one below the size IPv6 needs to run at all: the kernel then
  never assigns it an IPv6 address and never accepts a router advertisement on it. `accept_ra` and `disable_ipv6` would
  do the same job, but both live under `/proc/sys`; the MTU is an ordinary device setting. The cost is a
  slightly smaller maximum segment size; no VPN of this record needs more than an IPv4 tunnel.
- Rights: `deploy/systemd/yt2aorg-openvpn.conf` is a drop-in for the systemd service that adds `CapabilityBoundingSet=CAP_NET_ADMIN`,
  `AmbientCapabilities=CAP_NET_ADMIN`, `RestrictAddressFamilies=AF_NETLINK` (added to the existing families) and,
  because the unit sets `PrivateDevices=true`, `BindPaths=/dev/net/tun` with `DeviceAllow=/dev/net/tun rw`: adding the
  device to `ReadWritePaths` alone does not reach through `PrivateDevices`. The shipped unit stays as strict as it is.
  At start the program empties its ambient capabilities in all threads and gives the right only to openvpn, so that
  yt-dlp, ffmpeg and Deno never have it. If that fails, the route is broken. It cannot be done in a program with cgo; releases have none.
- **One process, one tunnel.** While it starts, openvpn goes through the servers of the profile, five seconds each and 25 in all; the next
  start begins with the one after them, or with the one that worked. Once connected, any restart of openvpn is a loss: all connections
  end, the process is ended, and a new one follows after the ordinary pause. `persist-tun` is not used, so the device goes with the connection.
- How soon the loss of a server is noticed depends on `ping` and `ping-restart`, which servers push; without them OpenVPN takes two minutes. TCP
  itself ends a connection that gets no answer for 45 s, so a download does not hang that long.
- A refused login rests for an hour. Servers lock accounts that try too often, but some also refuse while the last
  session has not ended. (The first version gave up until a restart.) Codes that are valid once and keys with a password cannot be used and say so.
- To stop: `signal SIGTERM`, 5 s, then a kill of this process only.

What it has in common with WireGuard (when a tunnel is opened, left alone and given up, and how a site is reached) is in
`tunnelroute`.

### Free public proxies

Off by default. It takes `routes.public.enabled: true`, at least one source, **and** `public` in the order. The warning appears in the
configuration guide, in `check`, `routes`, the web interface and at every start: *strangers run these proxies; they can record what is
fetched and break it off, and some are hijacked machines.*

- No source is built in. A source is an `https` address of a text list (`host:port` or `scheme://host:port` per line): 1 MiB, 5,000 lines,
  20 s, no redirect to another host, at most once an hour. It is fetched directly, because it is not a video site.
- Only numeric addresses count. Private, shared (`100.64.0.0/10`), loopback, link-local, multicast, reserved and unspecified ones are
  refused, also written as IPv4 in IPv6, and those of the machine.
- At most 4 are tested at a time and 40 per hour, against `routes.check.address` with TLS verification. The best 5 by success, then speed,
  are kept in memory. Two failures drop one for a day. An answer with a certificate error drops it at once.
- No cookies, logins, passwords or keys: the table above, in `route.Allowed`.
- ffmpeg never gets a request of its own on this route: [see above](#ffmpeg-and-certificate-checks). A stranger's
  proxy sees at most an `http://` CONNECT to a verified host and port, never the decrypted content of a segment
  fetched without a check.

### Settings

```yaml
proxy: ""                         # as before
routes:
  order: [home, office]           # empty: as before. Add direct only if downloads may go without a route
  named:
    home:
      type: wireguard
      file: routes/home.conf      # below the config directory, chmod 600
    office:
      type: proxy
      address: socks5h://proxy.example:1080   # never with a password
      login_file: routes/office.login         # user name and password on two lines
    abroad:
      type: openvpn
      file: routes/abroad.ovpn
      login_file: routes/abroad.login
      dns: [10.8.0.1]             # only when the profile and the server name none
  check:
    address: https://checkip.amazonaws.com/
    speed: https://speed.cloudflare.com/__down?bytes=5000000
  public:
    enabled: false
    sources: []
```

- Built so far: `type: proxy` with `address` and `login_file`, `type: wireguard` with `file` and `dns`, `type: openvpn` with `file`,
  `login_file` and `dns`, `order` and `check`. `public` comes with its commit and is refused until then.
- Two routes cannot have the same `file`, because they would push each other off the server.
- Names: `[a-z0-9-]{1,32}`, not `direct`, `proxy` or `public`. Secret files must be regular, belong to the user or root and be closed to others;
  on Windows only the first is checked.
- **`proxy` and `--proxy` do not change.** Without `routes.order` nothing here takes part: the address goes to yt-dlp and the HTTP clients
  exactly as now. With `routes.order`, `proxy` must be named in it, as `proxy`, and is then a route like the others; otherwise the
  configuration is refused, because nobody could tell what counts. `--proxy` still replaces everything for its command.
- `--route NAME` for `archive`, `jobs run` and the look-ups of `jobs add` limits a command to one route of the order.
- A route is defined in `config.yaml` only. Interfaces never take a key, a password or a source.

### Interfaces

| Where | What |
|---|---|
| CLI | `yt2aorg routes` (state, reason, rests), `routes test [NAME] [--site ADDRESS]`, `routes on\|off NAME`; `--json` |
| Web | a page under *Settings*: the same; `GET /api/v1/routes`, `POST /api/v1/routes/{name}/test`, `/on`, `/off`; administrators only |
| Bot | `/routes` for administrators, with buttons to test and to switch on or off |
| `check`, `/check` | one line per route: a warning while another one works, an error when none does |
| Jobs | the reason `route_down` or `route_not_allowed` in both languages. No exit address and no route name goes into item metadata |

`routes test` shows whether the route works, the visible address with and without it, the time to connect and the speed over at most 5 MB.
It asks only the two addresses under `routes.check`; both are configurable, and an answer counts only if it is an IP address. `--site` asks the
named video site once, keeps its pauses, and says before that it will. While the route rests there, it does not ask.

### Secrets

Files only, as above. The table `proxies` stays unused. The redactors of `ytdlp` and `safeJobError` learn the credentials of each pass and of each
`login_file`. Errors of routes are typed and are built from the route name and a fixed reason, not from texts of libraries, profiles or
servers. The backup of the queue holds neither rests nor switches of routes. `metadata` already removes the exit address (`ip=`); a test
adds the loopback address.

### Google Colab

The gate is built in one function in `internal/wire`. On Colab it refuses every configured route, `proxy` and `--proxy` with one message
that names Colab's rule and leads to a server of one's own. It must not go on directly, because the user believes in a route. The notebook
sets `YT2AORG_PLATFORM=colab` for the program. The program also looks for `COLAB_RELEASE_TAG`: no official description of it was found,
but Google's own open source `colabtools` reads it (`google/colab/_serverextension/_handlers.py`, looked at on 2026-12-25).

### Schema

One migration, `015_routes.sql`:

```sql
CREATE TABLE route_rests (
    route TEXT NOT NULL, site TEXT NOT NULL,
    not_before TEXT NOT NULL, strikes INTEGER NOT NULL, updated_at TEXT NOT NULL,
    PRIMARY KEY (route, site)
);
CREATE TABLE route_switches (route TEXT PRIMARY KEY, updated_at TEXT NOT NULL); -- a row means off
```

Another branch may add a migration as well. The number stands in four places only: the file name, its `go:embed` line, `schemaVersion`,
and the changelog. The variable is `routeSchema`, the last entry of `allMigrations`; tests look for the tables and not for the number. It
changes no existing table, so it can go behind any other migration. Whoever merges second renumbers, before a release. Both tables are entered
as private in `snapshot_test.go`.

`ResumeSite` also ends the rests of the site. A restart after a change of `config.yaml` or the cookies file ends all rests that are
older than the change, like the pauses.

## Test plan

Everything runs on this computer against fakes; no test needs a VPN, a video site or root.

| Part | How |
|---|---|
| Policy | table over every kind × purpose × login × plain; a new kind or purpose without a line fails |
| Gate | fake runtimes and clock: order, stickiness, off, down, rest, `direct` only when listed, race detector |
| Loopback proxy | no, wrong and returned credentials; private targets; plain http for `public`; broken off when the route goes down |
| Proxies | fake http, https and SOCKS5 servers that record whether they got a name or an address; password; dead server |
| WireGuard | a second user-space peer in the test (`wgtest`) over loopback UDP, with a DNS server and sites inside; lost peer; wrong keys; IPv6; keepalive; nothing left after the end; every key of `wg-quick`, and a fuzz test |
| OpenVPN profile | allow list with good and bad profiles, fuzz test: what is written never holds a directive outside the list |
| OpenVPN process | a fake `openvpn` (the test binary) that speaks the management protocol: states, passwords, wrong password, silence, crash |
| OpenVPN for real | client and server (`ovpntest`) in user and network namespaces of their own when `openvpn` is there; otherwise skipped **with a line that says so**, or failed with `YT2AORG_OPENVPN_REQUIRED=1`. Compares routes and `resolv.conf` before and after, counts packets on the default route, and injects a router advertisement to check the device's MTU still stops it |
| ffmpeg and certificates | a fake site with a certificate that changes after the first request; ffmpeg 7 and 9 with and without `-tls_verify 1`, a `public` pass refused by the format selector |
| Formats without proxy support | rtmp, rtsp, mms and ws refused by the selector for every kind but `direct` |
| Public | hostile lists: huge, endless, private and mapped addresses, names, redirects; a proxy that shows its own certificate |
| No leak | `test/journeys` with a fake site that only the route can reach: yt-dlp, HLS by ffmpeg, live, chat, avatars, feeds, `urlcheck`. The tools run with a DNS that records questions; none about the site may arrive |
| Failing closed | the route is cut in each stage; the fake site counts direct visits: 0 |
| Moderate use | the fake site measures the time between requests with one and with three routes |
| Uploads | the fake archive.org is reached directly with every kind of route; no pass is asked for |
| Secrets | markers in all files; search logs, errors, `/proc/*/cmdline`, database, items and the queue backup |
| Unchanged | the present tests of `proxy` pass without an edit |
| Colab | every kind, `proxy` and `--proxy` refused; no connection attempted |

## Order of commits

Each one passes `make lint` and the tests, and brings its texts in both languages, its documentation and its changelog entry.

1. `feat(route)`: words, policy, gate with fakes; architecture test with today's exceptions listed
2. `feat(config)`: `routes`, secret files; settings page shows names and kinds only
3. `feat(routefront)`: loopback proxy
4. `feat(routeproxy)`: the four schemes
5. `refactor(wire)`: one function builds `FetchOptions` and the HTTP transports; no change in behaviour
6. `feat(ytdlp)`: passes in `runSession`, live processes and live feed; feeds, chat, avatars and `urlcheck`; formats
   without proxy support (`rtmp`, `rtsp`, `mms`, `ws`) dropped from the selector for every route but `direct`
7. `feat(sqlstore)`: migration; rests per route, one pause per site over all routes
8. `feat(app)`: `route_down` hold, `route_not_allowed`, keeper; `serve`, `archive`, `jobs run`; refusal on Colab
9. `feat(cli)`: `routes`, `routes test`, `--route`, `check`. **From here proxies are usable**
10. `feat(routewg)`: WireGuard
11. `feat(routeshare)`: one tunnel for several processes
12. `feat(routeovpn)`: profile parser; then process, device and rights; then the systemd drop-in and its guide
13. `feat(web)` and `feat(bot)`: routes page and `/routes`
14. `feat(routepublic)`: free proxies, last, because everything that restrains them has to exist first, including the
    `m3u8:native`-only rule and the refusal of live HLS that needs it ([ffmpeg and certificate checks](#ffmpeg-and-certificate-checks))
15. `test(journeys)`: no leak, failing closed, moderate use, secrets; status of this record and of ADR-0009

The refusal on Colab is in commit 8, before any command can use a route.

## What was tried

With OpenVPN 2.7.10, on 2026-12-25, in user and network namespaces on this computer, without root: a real server in a network of its own, with
DNS and the sites behind it, pushes `redirect-gateway`, routes for IPv4 and IPv6, an IPv6 address and DNS.

- As an ordinary user who has `CAP_NET_ADMIN` as an ambient capability, as from systemd: a page and 20 MiB came through the tunnel, a program started
  beside it had no right at all, routes and `resolv.conf` stayed the same, no packet went to the default route, and neither the
  password nor the key was in any process argument. When the server vanished, a connection that only waited ended, and the route came back
  by itself after the server. No process or device was left.
- The same in a transient user unit with the hardening of the shipped one and the lines of the drop-in, except for
  `RestrictNamespaces` and the empty capability sets, which the test cannot have.
- With `rp_filter` 1 for the machine and 2 for the device the answers came; the machine stayed at 1. Without any default route they did not.
- A forged router advertisement changed nothing at an MTU of 1279, and at 1500 it brought a default route.
- Wrong password, foreign certificate, silent server, unknown cipher and a server with public addresses each gave their own reason.
- The finished program with the real yt-dlp and ffmpeg in the sandbox of `test/journeys`, the same journeys as with WireGuard: `archive`, a recording by
  `serve`, `routes` and `archive` beside it, and a server that vanishes in the middle of a download while the sites can be reached directly. Every request to the
  sites came through the tunnel and every one to archive.org directly. There the program ran as root of the sandbox; a command without the right
  used the tunnel of the server.

With WireGuard, on 2026-12-25, without root: a second WireGuard peer in the test process serves DNS and the sites, whose names
and addresses exist only behind it.

- The finished program with the real yt-dlp and ffmpeg in the sandbox of `test/journeys`, on a computer that did not know the names
  of the video sites: `archive`, a recording by `serve`, and `routes` and `archive` beside the running server, over one tunnel. Every
  request to the sites came from the address of the peer and every one to archive.org directly. Routes, interfaces and
  `resolv.conf` were the same afterwards, the `PostUp` of the file did not run, and neither key was found in any output, file or
  process argument.
- The peer vanished in the middle of a download while the sites could be reached directly: no request came that way, the job
  waited with the reason, and was archived by itself after the peer had come back.
- yt-dlp and ffmpeg one by one: a file, DASH, HLS by both, and HLS over IPv6 alone.
- Wrong own key, wrong key of the server and wrong shared key; an idle tunnel with and without keepalive; closing a tunnel
  unused, while it starts, idle and under load, 75 times each, without a goroutine left.
- The tests of the tunnel in a transient user unit with the `RestrictAddressFamilies` and `NoNewPrivileges` of the shipped one: they pass,
  and with the library's own socket they fail with "address family not supported by protocol".
- 40 MiB in one connection with both ends in one process: 69 MB/s. That says nothing about the server or a distant provider.

With the core, on 2026-12-25: the finished program with the real yt-dlp 2026.12.12 and ffmpeg n9.1 in the sandbox of
`test/journeys`, against copies of the sites. A computer that did not know the names of the video sites archived a video and
recorded a stream through a proxy; archive.org was reached only directly. The only proxy was cut in the middle of a
download while the site could be reached directly: no request came that way, from `serve`, `archive` or `jobs run`. YouTube's
copy suspected the address of one proxy: it was asked once, and the videos went on through the other one with the ordinary
pause. HLS by ffmpeg went through a `socks5` route, which ffmpeg alone would have ignored. No real proxy, provider or
video site was used, and nothing was tried on the server.

Before that, two sessions, on 2026-12-25. The first, by the author of this record: Linux 6.18, OpenVPN 2.7.10, in an unprivileged
user and network namespace, without contact to any server.

- An address set with `SIOCSIFADDR` on a tun device became a `/32` and added no route. A socket bound to the device reached a foreign
  IPv4 address although the default route pointed elsewhere, and got its answer with `rp_filter` 0 and 2, not with 1. IPv6: "network is
  unreachable".
- A real server pushed `redirect-gateway`, a route and DNS. With the options above the client connected, the routes stayed the same, the
  address and the DNS server could be read from the management connection, and the arguments held no secret.
- When the management connection was closed, OpenVPN ended in 0.03 s. The old socket and a new one then failed with "no such device", and no
  packet left by the default route.
- A program with wireguard-go and netstack built without cgo for Linux, Windows, macOS and FreeBSD. No tunnel was opened with it.

The second, a challenge of the points above and of the ones this record had only asserted, with a fake site, a
recording DNS server and a fake proxy in an isolated network namespace on the same machine, and a WireGuard pair of
netstacks in one process over loopback UDP:

- **WireGuard end to end.** The client got a name resolved by a DNS server that only exists inside the tunnel, a
  page and a 300 MiB file through a loopback proxy, with no packet of either on the machine's own interface. When the
  peer went away, an already open connection simply hung — nothing in netstack notices — so the front must close it
  itself on `down`, as it already does.
- **OpenVPN with only `CAP_NET_ADMIN`.** Client and server as uid 1000 with every other capability dropped and
  `NoNewPrivs` set, not just an unprivileged namespace: the same result as before, so the drop-in's single
  capability is enough.
- **A socket bind needs no right at all.** `SO_BINDTODEVICE` on an already created, not yet bound socket worked with
  a capability set fully empty; the record's claim about Linux 5.7 holds without any privilege, not just for a
  process that has the one the device itself needed.
- **The IPv6 gap.** A tun device brought up with the kernel's defaults accepted a router advertisement forged inside
  the tunnel and gave the whole machine a default IPv6 route through it — ProtectKernelTunables, NoNewPrivs and the
  route options above do not touch this, it is ordinary kernel autoconfiguration. An MTU of 1279 set before the
  device came up stopped it completely: no IPv6 address, no accepted advertisement, no route. This is new in this
  record; the mitigation is in the OpenVPN section.
- **yt-dlp and ffmpeg, request by request**, through a recording HTTP and SOCKS5 proxy: yt-dlp's own requests,
  impersonated or not, always went through it, by name, for `http`, `https`, `socks5` and `socks5h`. ffmpeg asked for
  anything but `http://` in `http_proxy` and connected directly, with its own DNS lookup on the machine, for HLS, and
  for `rtmp`, `rtmpe` (through `rtmpdump`), `rtsp` and `mms` regardless of any proxy setting. A build of ffmpeg 7 with a
  certificate swapped in after the playlist fetched every HLS segment successfully, even with `-tls_verify 1` given:
  the check covers the first request only. yt-dlp's own native HLS downloader refused the same swap immediately.

Not proven: a VPN with a real provider or over a real network, with packets lost or put in another order; OpenVPN under the real systemd service with
the drop-in, OpenVPN 2.5 and 2.6 (only their source was read), OpenVPN over TCP, any real VPN provider, the speed of netstack on the server, and above
all whether YouTube accepts the address of a given route. An address of a data centre may meet the same bot check.
`phantomjs`, used by a few extractors, was not tried; nothing found shows it asks for a proxy.

## For the owner to confirm

1. Routes are used in a fixed order. ADR-0009 also planned round-robin; it is dropped, because it only spreads requests.
2. All free proxies rest together after a bot check. They carry no login, so videos that need one wait.
3. `--proxy` and `proxy` are refused on Google Colab too.
4. There is no setting that sends uploads through a route.
5. `proxy` alone stays as it is, with a known weakness, which the guide will name: an ffmpeg download (HLS without
   `m3u8:native`, live HLS, `rtmp`, `rtsp`, `mms`) ignores every proxy that is not `http://`, including any `socks5`
   or `socks5h`, and goes direct, with its own DNS lookup on the machine. yt-dlp's own requests do not have this
   weakness for `socks5` or `socks5h`. The same proxy as a route has neither, because the front is always `http://`.
   Separately, every ffmpeg older than 9.0 skips checking the site's certificate by default for anything it does
   fetch; that is unrelated to the route and already true today.
6. A tun device can pick up an IPv6 default route from inside the tunnel by plain kernel
   autoconfiguration, without OpenVPN's `redirect-gateway` or `route` being involved. Setting its MTU below 1280 before
   bringing it up closes this and is in the design now. Please check whether a different fix is wanted instead.
7. OpenVPN needs `CAP_NET_ADMIN` for the service. OpenVPN 2.7 could instead hand its packets to our program (`--dev-node unix:`), without rights
   or a device. That was made for tests and few distributions ship 2.7, so it is not chosen now. The runtime port allows it later.
8. An OpenVPN server that gives out public addresses is refused, because its choice could cut off any site or the owner's own computer.

## Alternatives

- *Network namespaces or policy routing*: robust, but both need root and change the network of the machine.
- *The kernel's WireGuard or `wg-quick`*: needs rights and runs the commands in the file.
- *`pull-filter` against pushed routes*: the manual calls it no security measure, because a server can evade it.
- *Giving yt-dlp the proxy address itself*: leaks with ffmpeg and `socks5://`, and nothing could check the login rule.
- *A login flag set by callers*: one forgotten caller would send cookies through a stranger's proxy.

## Consequences

- WireGuard is the recommended kind: no rights and no device. With OpenVPN, the VPN's network can reach services of the server that listen on all
  addresses, such as SSH; the guide says so.
- Everything goes through one more hop on the machine. The WireGuard library and gVisor make the program
  about 6.6 MB larger (Linux, 34 to 40.7 MB), and an open tunnel holds about 37 MB of memory.
- A mistake in the gate affects every download. That is the price of a single place, and why it comes first and with the most tests.
- Two routes at one provider may share an address. The program cannot know that; `routes test` shows it.
