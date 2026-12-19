# btproxy

A Bluetooth proxy for Home Assistant that runs without an ESP32. It turns a Linux machine, OpenWrt router or
Windows PC with a built-in adapter or USB Bluetooth dongle into an ESPHome-compatible BLE proxy, written in Go.
Home Assistant adds it through the ESPHome integration (port 6053) like an ESP32 proxy, then scans and connects to
BLE devices through the host's adapter: the kernel's Bluetooth stack on Linux, with no `bluetoothd` or D-Bus, and
WinRT on Windows. On a Linux host that keeps `bluetoothd` for other devices, it uses BlueZ over D-Bus
instead; see [Backends](#backends).

Not related to [conorpp/btproxy](https://github.com/conorpp/btproxy), a Bluetooth man-in-the-middle tool.

Tested on an OpenWrt router (23.05 and 25.12, MT7620A, mipsle, 128 MB RAM, RTL8761B USB stick), a Raspberry Pi 3
(built-in adapter, arm64) and Windows 11 (Intel adapter, tray and service), with Home Assistant 2026.11. The fake
backend passes an end-to-end test with `aioesphomeapi`.

## Features

- Advertisements batched like ESPHome, with an optional [filter](#advertisement-filter).
- Connections with GATT read, write and notify, slot reporting and cache clearing; radio-level connect failures
  are retried and scanning pauses while connecting, as on an ESP32 ([Scanning](#scanning)).
- Pairing and unpairing from Home Assistant ([Bonded devices](#bonded-devices)).
- [Connection parameter](#connection-parameters) changes: exact on Linux, presets on Windows 11, and optionally the
  proxy's own on every connection, for adapters that lose data at the interval a device asks for.
- Active and passive scanning, mode changes from Home Assistant.
- [Log streaming](#logs), diagnostic [sensors](#sensors), a scanning switch and restart buttons
  ([Controls](#controls)), and an [update entity](#updates) with the latest release.
- Optional [encryption](#encryption), with a key Home Assistant can [set](#key-set-by-home-assistant).
- [mDNS](#mdns) discovery that skips container, VM and VPN interfaces.
- A settings file, an optional password-protected [settings page](#settings-page) and optional
  [Prometheus metrics](#metrics).
- Linux: raw advertisements from the HCI monitor, [several adapters](#several-adapters) as separate devices or
  pooled into one, connections kept off the router's [Wi-Fi channel](#wi-fi-next-to-the-adapter), recovery from
  hangs and adapter loss.
- Windows: installs itself, tray icon, Start with Windows, log file, [service](#windows-service) updated from the tray
  ([Windows](#windows)).
- Packages: a signed OpenWrt feed with a LuCI page ([OpenWrt](#openwrt)), deb and rpm packages with signed apt and
  dnf repositories ([Debian, Ubuntu and Fedora](#debian-ubuntu-and-fedora)), and a [container image](#docker).

Not supported: IPv6 mDNS.

## Compared with other proxies

As of 2026-11, against ESPHome's `bluetooth_proxy` on an ESP32 and
[denvera/bt-proxy](https://github.com/denvera/bt-proxy) (Python and bleak, ESPHome API 1.10). All three make
GATT connections and discover over mDNS. "?" means not checked.

| Feature | btproxy | ESPHome ESP32 | denvera/bt-proxy |
|---|---|---|---|
| Runs on | Linux (no BlueZ needed), Windows 10 2004+ and 11; static binary, 4.1 to 4.8 MiB on Linux, 8.1 MiB on Windows | ESP32 | Linux (BlueZ), Python |
| Advertisements | Linux: raw from HCI monitor, else rebuilt; Windows: rebuilt | raw | rebuilt by bleak |
| Passive scanning | Linux: kernel 5.10+; on BlueZ also `bluetoothd --experimental` | yes | yes |
| Retry of radio connect failures | yes | ? | yes |
| Pairing, unpairing | yes (Just Works) | yes | no |
| Cache clearing | yes, bonds kept | yes | reported, nothing cleared |
| Connection parameters | Linux: exact, and can hold its own; Windows 11: nearest preset | yes | no |
| API encryption | yes, off by default; Home Assistant can set the key if allowed | yes | no |
| Diagnostic sensors | proxy statistics and health | general ones if added in YAML | no |
| Controls in Home Assistant | scanning switch, restart buttons | if added in YAML | no |
| Advertisement filter | allow/deny lists | ? | no |
| Several adapters | Linux: one device each, or pooled into one | n/a | one per process |
| Settings | flags, file, web page; LuCI page on OpenWrt; Windows tray | YAML, compiled in | flags |
| Recovers from hangs | adapter hangs and loss; on BlueZ also `bluetoothd` restarts | n/a | restarts ?; on a hang it backs off and logs a hint |

Shelly Gen2+, the Ruuvi Gateway and Theengs / OpenMQTTGateway relay advertisements but cannot connect.

An ESP32 is the better proxy where you only have USB power: cheap, and its radio does BLE alone. btproxy fits
where a Linux box or Windows PC with an adapter already sits in the right room. A USB stick next to a router's
2.4 GHz radio can do badly: on the router above, many connects fail at the radio level (HCI reason 0x3e).

## FAQ

### Can Home Assistant use a Bluetooth proxy without an ESP32?

Yes. btproxy speaks the same ESPHome API, so Home Assistant treats it like an ESP32 proxy, with no ESPHome
firmware or YAML involved. See [Compared with other proxies](#compared-with-other-proxies) for where an ESP32 is
still the better choice.

### Can a USB Bluetooth dongle on a router be a proxy?

Yes, if the kernel has a driver for the dongle. The tested setup is an RTL8761B stick on OpenWrt 23.05; [Deploy](#deploy) lists
the packages. Expect some failed connects with the stick next to the router's 2.4 GHz radio.

### Does it run on a Windows PC?

Yes, with no drivers or runtime to install beyond an LE adapter. Windows 11 is tested and Windows 10 2004+ is not.
[Windows](#windows) lists what has not been tried against a real device yet.

### Does it run on a Raspberry Pi?

Yes. The releases include deb packages for Raspberry Pi OS (arm64 and armhf), see
[Debian, Ubuntu and Fedora](#debian-ubuntu-and-fedora). It has run on a
Raspberry Pi 3 with its built-in adapter, using the arm64 build and the kernel backend; [Backends](#backends) lists
what that covers.

## Install

OpenWrt has packages and a signed feed: see [OpenWrt](#openwrt). Debian, Ubuntu, Raspberry Pi OS and Fedora have deb
and rpm packages: see [Debian, Ubuntu and Fedora](#debian-ubuntu-and-fedora). Otherwise, download the archive for your platform
from the [releases](https://github.com/yuzi-co/btproxy/releases) and unpack it (`tar xzf` on Linux, a `.zip` on
Windows), then see [Deploy](#deploy) below. With Go 1.27.5 or newer: `go install github.com/yuzi-co/btproxy/cmd/btproxy@latest`. There is also a
[Docker image](#docker) for Linux hosts.

## Deploy

### OpenWrt

Install the package for your router's instruction set: `mipsle` (such as MT7620 and MT7621), `armv7`, `arm64` or
`amd64`. There is no build for big-endian MIPS, which includes ath79. The dependency, the kernel's Bluetooth support,
comes from OpenWrt's feeds, and the service starts straight away. BlueZ is not needed.

OpenWrt 25.12 and newer, from the signed feed (replace `mipsle` with your instruction set):

```sh
wget -O /etc/apk/keys/btproxy.pem https://yuzi-co.github.io/btproxy/keys/btproxy.pem
echo https://yuzi-co.github.io/btproxy/apk/mipsle/packages.adb >> /etc/apk/repositories.d/customfeeds.list
apk update
apk add btproxy
```

OpenWrt 24.10 and older:

```sh
wget -O /tmp/btproxy.pub https://yuzi-co.github.io/btproxy/keys/usign.pub
cp /tmp/btproxy.pub /etc/opkg/keys/$(usign -F -p /tmp/btproxy.pub)
echo "src/gz btproxy https://yuzi-co.github.io/btproxy/opkg/mipsle" >> /etc/opkg/customfeeds.conf
opkg update
opkg install btproxy
```

- Upgrade with `apk update && apk upgrade btproxy` or `opkg update && opkg upgrade btproxy`. The feed holds only
  the latest release, and also has `luci-app-btproxy`.
- Tested on a 23.05 router, and in OpenWrt 23.05, 24.10 and 25.12 containers.
- Adding the key trusts it for every package on the router, not only for btproxy, and OpenWrt has no way to revoke
  it. If you would rather not, install from a package file instead.

Without the feed, download the package file and install it, then run the same commands to upgrade; settings stay.
`--allow-untrusted` is there because the files are not signed. opkg on 23.05 and apk do not install a package file
from an `https://` URL themselves, hence `wget`.

```sh
# 25.12 and newer
apk update
wget -O /tmp/btproxy.apk https://github.com/yuzi-co/btproxy/releases/latest/download/btproxy-linux-mipsle.apk
apk add --allow-untrusted /tmp/btproxy.apk
# 24.10 and older
opkg update
wget -O /tmp/btproxy.ipk https://github.com/yuzi-co/btproxy/releases/latest/download/btproxy-linux-mipsle.ipk
opkg install /tmp/btproxy.ipk
```

A router that installed from a package file moves onto the feed with `apk add btproxy && apk upgrade btproxy`, as apk
pins a file install to that file, or with `opkg upgrade btproxy`.

- Wi-Fi: set `avoid_wifi` to `auto` to keep Bluetooth connections off the channels the router's 2.4 GHz Wi-Fi
  uses, see [Wi-Fi next to the adapter](#wi-fi-next-to-the-adapter).
- Flash: the mipsle package takes about 1.75 MB (1.47 MB for `btproxy-nobluez`), on top of the stick's firmware.
  Removing BlueZ with its dependencies frees roughly 3 MB (3.3 MB on the test router), unless something else needs them: `opkg remove bluez-daemon` and so on,
  or `apk del bluez-daemon`. The package manager refuses when that does not fit. opkg asks for the whole package to
  be free even for an upgrade, which replaces the old copy: if `df /overlay` shows that it does fit, add
  `--force-space`.
- A smaller build without BlueZ support is in the feed as `btproxy-nobluez`, see [Without BlueZ](#without-bluez).
- The stick's firmware is yours to pick: install it too, such as `rtl8761bu-firmware`.
- Settings: the LuCI page below, or `/etc/config/btproxy`, then `uci commit btproxy && /etc/init.d/btproxy reload`.
  An option set there locks that field on the settings page, and an empty one leaves the field to the page.
  `extra_args` takes any other flag.
- An upgrade may print `resolve_conffiles: Existing conffile /etc/config/btproxy is different` under "Collected
  errors", and leave the package's default as `/etc/config/btproxy-opkg`. That only means your settings were kept,
  and the copy can go.
- Encryption: the LuCI page generates a key. Or put the key in `/etc/btproxy.key` (`chmod 600`), and the service
  passes it when the file exists. OpenWrt's busybox has no `base64`, so generate that one elsewhere.
- Settings page: set `ui` (such as `:8080`) and put a password in `/etc/btproxy.uipass` (`chmod 600`). With LuCI
  there is no need for it.
- The kernel backend keeps bonds in `/etc/btproxy`, on flash. On BlueZ, `/var/lib/bluetooth` is on tmpfs: link it to
  flash, to `/etc/bluetooth/keys`, so bonds survive a reboot.
- `sysupgrade` keeps the settings, the key, the page password, `/etc/btproxy` and `/etc/bluetooth/keys`. It does not
  keep packages, so install this one again afterwards.

For a page in LuCI, under Services, Bluetooth proxy, add `luci-app-btproxy`: `apk add luci-app-btproxy` or
`opkg install luci-app-btproxy` from the feed, or `luci-app-btproxy.apk` or `.ipk` from the release, installed like
the main package. It is the same package for every instruction set, and took 24 KB of flash on the test router, plus
`luci-base` if the router has no LuCI.

The page has the settings above, starts and stops the service, shows its status and recent log, and generates,
replaces or removes the key in `/etc/btproxy.key`. It shows a new key once, in the browser that generated it, and
its access rules do not let it read the key file. Those rules still amount to root: the page sets the bluetoothd
restart command and extra flags, which btproxy runs with as root, so grant them only to LuCI users who may be root.
The key travels the way LuCI's own traffic does, so over plain HTTP unless LuCI uses HTTPS. The status (clients, connections, advertisement rate, scanner, last problem) comes
from the [status file](#status-file) the service writes to `/var/run/btproxy-status.json`, in RAM.

#### Without BlueZ

`btproxy-nobluez`, in the feed and on the release page, is `btproxy` built without the `bluez` backend: it only
drives the adapter through the kernel, as the [kernel backend](#backends) does. The binary is about 0.85 MB smaller
(mipsle: 4.1 MB instead of 5.0 MB). On flash, which is compressed, the package is about 0.3 MB smaller.

It is not needed to do without BlueZ: `btproxy` does not depend on BlueZ either, and runs the kernel backend unless
`bluetoothd` runs. Removing BlueZ is what frees most flash, about 3 MB (see Flash above).

It works where the kernel backend works:

- Nothing on the router runs `bluetoothd`. With it running, the proxy does not start, where `btproxy` would use BlueZ.
  A router that needs BlueZ for something else stays on `btproxy`.
- The kernel's HCI monitor can be read, as it can on OpenWrt as root. `btproxy` falls back to BlueZ when it cannot;
  this one has nothing to fall back to.
- `backend` is empty, `auto` or `kernel`. `bluez` is refused as an unknown backend.

Bonds made under BlueZ are copied from `/var/lib/bluetooth` on the first start, as with `btproxy`.

Install it instead of `btproxy`, or switch with one of these, and back the same way with the names swapped. The
settings and the LuCI page stay:

```sh
apk add btproxy-nobluez '!btproxy'                                     # 25.12 and newer
opkg remove --force-depends btproxy && opkg install btproxy-nobluez    # 24.10 and older
```

Upgrade it with `apk upgrade btproxy-nobluez` or `opkg upgrade btproxy-nobluez`. The update entity in Home Assistant
on 24.10 and older gives that command.

To install by hand, copy the binary to `/usr/bin/btproxy`,
[btproxy.init](contrib/openwrt/btproxy.init) to `/etc/init.d/btproxy` and
[btproxy.config](contrib/openwrt/btproxy.config) to `/etc/config/btproxy`.

### Debian, Ubuntu and Fedora

The releases have deb and rpm packages for amd64, arm64 and armv7 (armhf), for any distribution with systemd. A
signed apt or dnf repository brings upgrades with the rest of the system:

```sh
# Debian, Ubuntu, Raspberry Pi OS
sudo curl -fsSLo /usr/share/keyrings/btproxy.gpg https://yuzi-co.github.io/btproxy/keys/btproxy.gpg
sudo curl -fsSLo /etc/apt/sources.list.d/btproxy.sources https://yuzi-co.github.io/btproxy/deb/btproxy.sources
sudo apt update && sudo apt install btproxy

# Fedora, RHEL, AlmaLinux
sudo curl -fsSLo /etc/yum.repos.d/btproxy.repo https://yuzi-co.github.io/btproxy/rpm/btproxy.repo
sudo dnf install btproxy
```

dnf asks to accept the key on the first install. Its fingerprint is `5D15 BAA8 3BB1 BC61 38D3 8DC4 7493 FF18 4AB2 8213`,
and it is in [contrib/linux/keys](contrib/linux/keys) too. The repositories hold only the latest release, for amd64,
arm64 and armhf (armhfp on dnf).

Without the repository, download the package for your machine and install the file; installing a newer one the same
way upgrades it, and installing from the repository later moves onto it:

```sh
sudo apt install ./btproxy-linux-arm64.deb
sudo dnf install ./btproxy-linux-amd64.rpm
```

The service starts straight away and on every boot, with the `auto` backend and the API unencrypted, as on OpenWrt.
Settings go in `/etc/btproxy/config.json`, the [settings file](#settings-page), such as
`{"area": "Garage", "encryption-key": "..."}`, then `sudo systemctl restart btproxy`. The keys of bonded devices are in
`/etc/btproxy` too. A flag the file cannot hold, such as `-backend` or `-ui-password-file`, goes in a drop-in from
`sudo systemctl edit btproxy`, which repeats the `ExecStart` line with it:

```ini
[Service]
ExecStart=
ExecStart=/usr/bin/btproxy -config /etc/btproxy/config.json -bluetoothd-restart "systemctl restart bluetooth" -backend kernel
```

Upgrades keep both the settings and the drop-in. Removing the package stops the service and keeps `/etc/btproxy`;
`apt purge` deletes it. The unit is [contrib/linux/btproxy.service](contrib/linux/btproxy.service), with the same
sandboxing as the one below. BlueZ is not a dependency: install it for the bluez backend.

### systemd and Windows

Other distributions with systemd: copy the binary to `/usr/local/bin/btproxy` and
[contrib/systemd/btproxy.service](contrib/systemd/btproxy.service) to `/etc/systemd/system/`, then
`systemctl enable --now btproxy`. The unit starts after `bluetooth.service` if that is enabled, without starting it or
depending on it, so the proxy survives a `bluetoothd` restart. Bonds on the kernel backend go in `/var/lib/btproxy`. For encryption, put the key in `/etc/btproxy.key` (`chmod 600`) and use the two
commented `ExecStart` lines, which pass it as a systemd credential. The unit runs as root with a read-only file
system and other sandboxing; a settings file the page should save needs its directory in `ReadWritePaths=`.

Windows: put the `-H windowsgui` build somewhere permanent, start it, allow it through the firewall (program
rule, or TCP 6053 and UDP 5353), tick Start with Windows in the tray, and configure on the settings page.

### Docker

The image is for Linux hosts on amd64, arm64 and armv7. It has been tried on a Raspberry Pi 3's built-in adapter,
with the command below and the kernel backend, the host's bond folder mounted in place of the volume. It connected to
two devices, one of them bonded. A user reports BlueZ from a container working on Ubuntu 26.04 with a passive sensor,
including two containers on one adapter ([#110](https://github.com/yuzi-co/btproxy/issues/110)). Not tried yet:
pairing a new device, and adapter recovery.

```sh
docker run -d --name btproxy --restart unless-stopped --network host \
  -v btproxy-bonds:/etc/btproxy -v /run/dbus:/run/dbus:ro \
  --read-only --cap-drop ALL --cap-add NET_RAW --cap-add NET_ADMIN --security-opt no-new-privileges \
  ghcr.io/yuzi-co/btproxy -name btproxy-docker
```

Or use [contrib/docker/compose.yaml](contrib/docker/compose.yaml). Flags go after the image name.

- Docker Desktop on Windows or macOS cannot reach the host's adapter, because containers run in a VM. Use the
  Windows binary instead.
- With `bluetoothd` running on the host it uses BlueZ, through the `/run/dbus` mount. Otherwise it uses the kernel
  backend, which keeps bonds in the `btproxy-bonds` volume. To copy BlueZ bonds on the first start, also mount
  `/var/lib/bluetooth:/var/lib/bluetooth:ro`.
- A container that starts before the host's `bluetoothd` picks the kernel backend, and logs an error once `bluetoothd`
  is up. Restart the container, or stop `bluetoothd`.
- On BlueZ, the proxy cannot restart a hung `bluetoothd` on the host: the image has no shell for `-bluetoothd-restart`, so
  there is no Restart Bluetooth stack button either. It power-cycles the adapter, then keeps retrying and reports
  failed until the host's `bluetoothd` is restarted.
- On BlueZ, passive scanning and `ConnectDevice` depend on the host's `bluetoothd --experimental`, as in
  [Scanning](#scanning).
- On Ubuntu, Docker's `docker-default` AppArmor profile blocks the system bus, so BlueZ fails with
  `An AppArmor policy prevents this sender ... member="Hello"`. A copy of `docker-default` with these rules added
  fixes it, as reported in [#110](https://github.com/yuzi-co/btproxy/issues/110). Docker does not keep that profile
  on disk: write it out from Docker's template under a new name, put it in `/etc/apparmor.d/` so that it loads at
  boot, load it now with `apparmor_parser -r`, and pass `--security-opt apparmor=<new name>` (in Compose, add
  `apparmor=<new name>` to `security_opt`). The rules assume that `bluetoothd` and the bus daemon run unconfined, as
  they do on a stock Ubuntu:

  ```
  dbus send bus=system path=/org/freedesktop/DBus interface=org.freedesktop.DBus
       member={Hello,AddMatch,RemoveMatch,GetNameOwner,NameHasOwner} peer=(name=org.freedesktop.DBus),
  dbus send bus=system peer=(name=org.bluez),
  dbus receive bus=system peer=(label=unconfined),
  ```

  The kernel backend does not use D-Bus and needs no change.
- For encryption, mount the key file read-only and pass `-encryption-key-file`. For the settings page, pass
  `-ui`, `-ui-password-file` and a `-config` file in a mounted directory.

## Build

Needs Go 1.27.5 or newer.

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64  go build -trimpath -ldflags="-s -w" -o dist/btproxy-amd64  ./cmd/btproxy
CGO_ENABLED=0 GOOS=linux GOARCH=arm64  go build -trimpath -ldflags="-s -w" -o dist/btproxy-arm64  ./cmd/btproxy
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath -ldflags="-s -w" -o dist/btproxy-armv7 ./cmd/btproxy
CGO_ENABLED=0 GOOS=linux GOARCH=mipsle GOMIPS=softfloat go build -trimpath -ldflags="-s -w" -o dist/btproxy-mipsle ./cmd/btproxy
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w -H windowsgui" -o dist/btproxy.exe ./cmd/btproxy
```

Sizes: arm64 4.1 MiB, armv7 4.3 MiB, amd64 4.4 MiB, mipsle 4.8 MiB, Windows 8.1 MiB. Without
`-H windowsgui` the Windows binary is a console program that logs like on Linux, with no tray.

`-tags nobluez` leaves out BlueZ and D-Bus and makes `kernel` the default backend: arm64 3.4 MiB, armv7 3.5 MiB,
amd64 3.6 MiB, mipsle 3.9 MiB. Releases have these builds only as the OpenWrt package `btproxy-nobluez`
([Without BlueZ](#without-bluez)): on a router the saving is only about 0.3 MB of flash, as flash is compressed.

`-tags nonoise` leaves out API encryption (about 0.2 MiB less on mipsle, 4.6 MiB); such a build refuses to start when
given a key:

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=mipsle GOMIPS=softfloat go build -tags nonoise -trimpath -ldflags="-s -w" -o dist/btproxy-mipsle ./cmd/btproxy
```

Generated code: `go generate ./internal/ble/winrt/gen` (WinRT bindings), `GOOS=windows go generate ./cmd/btproxy` (tray icon; the directive is in a Windows-only file). The flag table below is checked against the settings table in `cmd/btproxy/settings.go` by `go test ./cmd/btproxy`; `go test ./cmd/btproxy -run TestReadmeFlagTable -update-readme` rewrites it.

## Run

Linux needs permission to use the adapter: root, or `CAP_NET_ADMIN` and `CAP_NET_RAW`, and without root a `-bond-dir`
it can write to. In a container it needs the
host network, since Bluetooth sockets only work in the initial network namespace. [Backends](#backends) has what
changes while `bluetoothd` runs. Windows needs only the binary and an LE adapter.

```sh
btproxy -name btproxy-bedroom -area Bedroom
```

Home Assistant discovers it over mDNS. Otherwise add it by hand: Add integration, ESPHome, host, port 6053.

| Flag | Default | Meaning |
|---|---|---|
| `-name` | `btproxy-<hostname>` | node name |
| `-friendly-name` | the name | friendly name |
| `-area` | | suggested area |
| `-mac` | first interface MAC that is neither locally administered nor a hypervisor's | unique id Home Assistant keys the device on |
| `-bt-mac` | the adapter's | Bluetooth address reported to Home Assistant, for an adapter without one |
| `-update-check` | `true` | see [Updates](#updates) |
| `-listen` | `:6053` | API address; see [several adapters](#several-adapters) |
| `-mdns` | `true` | advertise over mDNS |
| `-mdns-iface` | all up IPv4 interfaces except container, VM, VPN | comma-separated, see [mDNS](#mdns) |
| `-metrics` | | Prometheus metrics address, see [Metrics](#metrics) |
| `-encryption-key`, `-encryption-key-file` | | see [Encryption](#encryption); also `$BTPROXY_ENCRYPTION_KEY` |
| `-encryption-provision` | `false` | let Home Assistant set the key; see [Encryption](#encryption) |
| `-backend` | `auto`, `winrt` on Windows | `auto`, `kernel`, `bluez`, `winrt` or `fake`; see [Backends](#backends) |
| `-connections` | `3` | connection slots per adapter |
| `-scan-mode` | `active` | `active` or `passive` |
| `-adv-allow`, `-adv-deny`, `-adv-deny-random` | | see [Advertisement filter](#advertisement-filter) |
| `-ble-adv` | `false` | send advertisements for Home Assistant's `ble_adv` integration; see [BLE advertisements for ble_adv](#ble-advertisements-for-ble_adv) (kernel backend) |
| `-scan-pause-on-connect` | `true` | stop scanning while connecting; see [Scan pause and connect retries](#scan-pause-and-connect-retries) (bluez, kernel and winrt backends) |
| `-connect-retries` | `3` | retries of a connect that fails at once on the radio or loses the link right after; `0` disables (bluez, kernel and winrt backends) |
| `-connect-retry-delay` | `1s` | wait before the first connect retry; doubles before each further one (bluez, kernel and winrt backends) |
| `-conn-interval`, `-conn-latency`, `-conn-supervision-timeout`, `-conn-devices` | the device's | hold connections at this interval, such as `7.5ms`; see [Connection parameters](#connection-parameters) (bluez, kernel and winrt backends) |
| `-adapter` | `hci0` | adapter, or comma-separated list; join with + to pool, see [several adapters](#several-adapters) (bluez and kernel backends) |
| `-agent` | `true` | register a BlueZ pairing agent (bluez backend) |
| `-raw-adverts` | `auto` | `auto`, `on`, `off`: use the HCI monitor, see [Advertisements](#advertisements) (bluez backend) |
| `-stall-timeout` | `3m` | restart scanning after this long without advertisements; `0` disables; on bluez in active mode only (bluez and kernel backends) |
| `-bluetoothd-restart` | | command run when `bluetoothd` hangs, such as `"/etc/init.d/bluetoothd restart"` or `"systemctl restart bluetooth"` (bluez backend) |
| `-usb-reset` | `false` | reset the adapter's USB device when nothing else brings scanning back; see [Hangs and recovery](#hangs-and-recovery) (bluez and kernel backends) |
| `-avoid-wifi` | | keep connections off the BLE channels these Wi-Fi channels overlap; see [Wi-Fi next to the adapter](#wi-fi-next-to-the-adapter) (bluez and kernel backends) |
| `-bond-dir` | `/etc/btproxy` | keys of bonded devices (kernel backend) |
| `-config` | Windows: `%LOCALAPPDATA%\btproxy\config.json` | settings file |
| `-ui` | Windows: 127.0.0.1, free port | settings page address; needs a password, see [Settings page](#settings-page) |
| `-ui-password`, `-ui-password-file` | | settings page password; also `$BTPROXY_UI_PASSWORD` |
| `-ha-controls` | `true` | offer the Scanning switch and the restart buttons in Home Assistant; `false` when the host that runs btproxy controls it |
| `-status-file` | | status as JSON, for scripts and the LuCI page; see [Status file](#status-file) |
| `-debug` | `false` | debug logging |
| `-tray` | on when there is no console | Windows tray icon |
| `-log-file` | | also log to this file (Windows) |
| `-service`, `-service-user` | | `install`, `update` or `uninstall` the Windows service, see [Windows service](#windows-service) |
| `-setup` | | `install` or `uninstall` btproxy for this user, see [Installing](#installing) |

### Backends

On Linux, the default `-backend auto` picks one at start and logs why:

- `kernel` uses the kernel's Bluetooth stack directly: the management socket, the HCI monitor and L2CAP sockets. It
  needs neither `bluetoothd` nor D-Bus, and has the adapter to itself: it refuses to start while `bluetoothd` runs,
  since two stacks driving one controller undo each other's work.
- `bluez` is picked while `bluetoothd` runs, or when the HCI monitor cannot be read. It is the backend for a host
  that needs `bluetoothd` for something else, such as headphones or a mouse, since the kernel backend cannot share
  the adapter with it. It stays supported; the kernel backend is the default and the one new work goes to first.
  A bonded keyboard or mouse reconnects with directed advertisements, which the controller drops while the proxy
  scans actively. So while one is bonded but not connected, the proxy stops active scanning for 1 s of every 2 s,
  and the kernel's own scan lets it back in, within about a second of a key press. A local keyboard comes first:
  this halves active scanning for as long as one is away, off or asleep, and only on such a host.

`auto` asks the kernel which programs hold a Bluetooth control socket, so it also sees a `bluetoothd` on the host of a
container. A `bluetoothd` that starts after the proxy is not stopped: the proxy logs an error within a minute, and
needs a restart to change backend. The OpenWrt init script and the systemd unit start the proxy after `bluetoothd`.

The kernel backend has run as root on the router under Status and on a Raspberry Pi 3's built-in adapter, with the
shipped systemd unit on the Pi.

- Tried with Home Assistant and two devices (a Tion Breezer 4S and a PAX Calima): scanning, connecting, GATT reads,
  writes and notifications, bonds copied from BlueZ, and pairing, once, with the Breezer.
- Docker: see [Docker](#docker).
- Not tried: running without root, unpairing, connection parameter changes, several adapters, losing and
  regaining the adapter, and the recovery steps.

It does not reduce the radio failures described under
[Scan pause and connect retries](#scan-pause-and-connect-retries): on the router they came at about the same rate as
on BlueZ.

To move a host from BlueZ, stop `bluetoothd` and restart the proxy. Its first start copies the bonds from
`/var/lib/bluetooth`. [Moving from BlueZ](docs/migrating-from-bluez.md) has the steps, checks and how to go back.

### Several adapters

`-adapter hci0,hci1` serves each adapter as its own ESPHome device (Home Assistant counts each as one scanner
with its own slots). The first is served as if alone. Each further one gets `-<adapter>` appended to the name
(`btproxy-gw-hci1`), its Bluetooth address as unique id, the next port (6054, ...) and its own mDNS record, so
the first one's Home Assistant entry is unaffected. `-listen :6053,:7053` sets each address. `-connections`,
`-scan-mode`, `-area` and the key apply to all.

On BlueZ, one pairing agent serves all adapters and `-bluetoothd-restart` runs at most once per 10 minutes for all. A
further adapter that cannot be opened at start is logged and skipped (restart the proxy once it is back); the
first one failing stops the proxy. Log lines are tagged with `node` and `adapter`.

`-adapter hci0+hci1` pools the adapters into one device instead, with the name, port and unique id the first
would have alone (an existing Home Assistant entry for `hci0` stays). Lists mix: `hci0+hci1,hci2` is two devices.

- Connection slots add up: `-connections` per adapter, so two adapters with the default 3 offer 6.
- Each device's advertisements come from the adapter that hears it best, so Home Assistant sees one steady
  RSSI. Another adapter takes over when it hears the device 5 dB louder, or the first has not heard it for 10 s.
- A connect goes through the adapter that heard the device loudest in the last 30 s and has a free slot. If it
  fails there, it is tried once on the next adapter, and the adapter that failed goes last for a minute: a hung
  adapter that still scans, whose connects time out after Home Assistant has given up, gets passed over from the
  next try on while its watchdog recovers it.
- A bonded device always connects through the adapter that holds its keys: bonds belong to the adapter's
  address. Pair it again to move it.
- An adapter that cannot be opened at start is left out of the pool; the proxy stops only when none opens.
- Sensors: restarts and recoveries are summed, the advertisement source and scan setting are listed per adapter
  (an adapter whose scan failed is marked "(failed)" there, while the others keep the device scanning), and
  Restart Bluetooth restarts the stack once (bluetoothd is shared).

Linux only: Windows has one Bluetooth adapter.

## Settings page

`-config FILE` is a flat JSON object of flag values, such as `{"friendly-name": "Garage", "connections": 3}`,
read at start. Command-line flags override it; a bad entry is logged and the rest apply. A file that cannot be
read or parsed stops the proxy, since it may hold the encryption key.

`-ui ADDRESS` (such as `:8080`) serves the status (clients, connections, advertisement rate, scanner state, last
warning or error) and a form for the settings relevant to the backend. Settings given on the command line show
as locked; `-bluetoothd-restart` and `-bond-dir` are never editable there. Saving validates, writes only
non-default values and, if anything changed, restarts the proxy (Linux: `exec` with the same PID, invisible to
procd or systemd; Windows: a new process).

- A password is required, or btproxy refuses to start: `-ui-password-file` (preferred), `$BTPROXY_UI_PASSWORD`
  or `-ui-password`. HTTP Basic, any user name, one-second delay after a wrong one. On Windows, a page on a
  loopback address can use a [login link](#windows) from the tray instead; it then answers only Host `localhost`
  or loopback (against DNS rebinding).
- The stored encryption key is never sent to the browser. Leave the field empty to keep it, type or generate a
  new one, or tick Remove; to read it, open the settings file.
- Per-process form token, cross-origin posts refused, nothing external. The Content-Security-Policy blocks
  other origins but allows the page's inline script and style.
- Plain HTTP: on an untrusted network keep it on 127.0.0.1 and use SSH (`ssh -L 8080:127.0.0.1:8080 router`).

### Status file

`-status-file FILE` writes the status the settings page shows to FILE as JSON every 5 s, and removes it when
btproxy stops. It is for what cannot reach the settings page, such as the LuCI page, which the OpenWrt service
feeds with `/var/run/btproxy-status.json`, and scripts. Only the user btproxy runs as can read it.

```json
{"updated":1764439200,"clients":1,"connections":0,"advert_rate":42.5,"scan_failed":false,
 "status":[{"key":"Version","value":"0.7.4"},{"key":"Home Assistant","value":"1 client connected"},...]}
```

`updated` is in Unix seconds: a file more than a few seconds old belongs to a btproxy that hung or was killed.
`status` holds the settings page's lines, in its order, as text.

The server is a minimal HTTP/1.1 implementation (`net/http` would add about 4 MB; this adds 64 KB, with or
without `-ui`): one request per connection, 16 KB body, 10 s per exchange, 8 connections.

### Metrics

`-metrics ADDRESS` (such as `:9101`) serves the numbers behind the diagnostic sensors at `/metrics`, in
Prometheus' text format, for Prometheus, Grafana Agent or VictoriaMetrics. It is off by default, and it runs
with or without the settings page: a server of its own, of the same minimal kind, with its own limit of 8
connections. An address that cannot be bound is logged and the proxy serves on without metrics.

| Metric | Type | |
|---|---|---|
| `btproxy_info{version,backend}` | gauge | always 1 |
| `btproxy_uptime_seconds`, `btproxy_memory_bytes` | gauge | memory on Linux only |
| `btproxy_clients`, `btproxy_connections`, `btproxy_connection_slots_free` | gauge | per `node` |
| `btproxy_connect_attempts_total`, `btproxy_connects_made_total` | counter | per `node` |
| `btproxy_adverts_total`, `btproxy_adverts_dropped_total` | counter | per `node`; `rate()` gives adverts per second |
| `btproxy_scanner_running` | gauge | per `node`, 1 or 0 |
| `btproxy_bluetoothd_restarts_total`, `btproxy_adapter_recoveries_total` | counter | per `node`, where the adapter counts them |

`node` is the device name, one per adapter or pool (see [Several adapters](#several-adapters)).

There is no password, as scrapers expect. Nothing in it is about devices nearby: counts only, no addresses
or names. It does show the proxy's own name and version, as mDNS already does, and how busy it is, so keep it
on a trusted network or on 127.0.0.1 with a local agent.

```yaml
scrape_configs:
  - job_name: btproxy
    static_configs:
      - targets: ['router.lan:9101']
```

## Windows

Windows 11 (tested) and Windows 10 2004+ (untested), pure Go over WinRT. Uses the default adapter, which must support LE and the central
role; `-adapter`, `-bond-dir`, `-agent`, `-stall-timeout`, `-bluetoothd-restart`, `-usb-reset` and `-raw-adverts` have no effect.

- Tray menu: status, Install... ([Installing](#installing)), Start with Windows, Run as a service, Settings..., Open log,
  Quit. Quit, logoff and shutdown
  withdraw mDNS.
- To update one that is not installed, quit the tray, replace `btproxy.exe` and start it again. With the service
  installed, the tray menu then
  offers **Update service to** the new version.
- Start with Windows writes `HKCU\Software\Microsoft\Windows\CurrentVersion\Run\btproxy` without flags, so
  settings go in the settings file.
- The settings page is on by default (127.0.0.1, free port; `-ui ""` turns it off). The tray opens it with a
  random URL token that becomes an HttpOnly, SameSite=Strict cookie, so other local users and sites cannot
  use it. With `-tray=false` the link is printed to the console only, not to the log.
- The settings page saves the settings file with access for its owner and SYSTEM only. A file written by hand
  gets that on the first save; until then it has its directory's permissions.
- Without a console, logs go to `%LOCALAPPDATA%\btproxy\btproxy.log` (rotated at 1 MB to `btproxy.log.1`,
  crash traces included); start errors show a message box.
- One instance per listen address; a second one says so and exits.
- An API port that Windows refuses (WSAEACCES, as for a port in a reserved block, below) does not stop the
  proxy: it logs why, shows "API port blocked" in the tray and on the settings page, and tries again (after 1, 2,
  5 and 10 s, then every 30 s) until the port is free. Other bind errors stop it, a port in use too: that is
  most likely another btproxy on the same adapter, which the single instance check misses when the address is
  written differently (`:6053`, `0.0.0.0:6053`). On Linux every bind error stops it.
- Windows reserves blocks of TCP ports at boot for Hyper-V, WSL and Docker, inside the dynamic port range. Where
  that range starts low (1024 on some PCs, rather than 49152), a block can land on 6053, and the proxy cannot
  bind it until the block is freed. btproxy warns at start when the API or metrics port is in the dynamic range,
  names the excluded range when a bind is refused, and keeps trying. To free the port, from an elevated prompt:
  `net stop winnat`, then `net start winnat` once btproxy serves. To keep it from coming back:
  `netsh int ipv4 set dynamicport tcp start=49152 num=16384`, and the same with `ipv6`.
- btproxy also warns at start when the API or metrics port is one a Windows service uses (such as 445 or 3389),
  and the settings page refuses such a port, or one inside a block Windows has reserved. A port under an
  exclusion added with `netsh int ipv4 add excludedportrange` stays usable: WinNAT leaves it alone, and btproxy
  can bind it.
- Home Assistant needs TCP 6053 in and, for discovery, UDP 5353; Windows Firewall asks on first start.
- On a laptop that switches between Ethernet and Wi-Fi, set a fixed `-mac`.

Tested on Windows 11 (Intel): scanning, mode changes, the scanning switch, connecting, discovery, reads, notification on/off, MTU
247, cache clearing, disconnect. Not yet tried against a device: writes, notification delivery, pairing,
unpairing a bonded device, link loss, radio off and on.

Differences from the Linux backends:

- Advertisements are rebuilt from WinRT's parsed sections in original order, so bytes match the air. Scan
  responses arrive as separate entries, except empty ones, which are dropped. Extended
  advertisements are included; PHYs are not reported.
- Windows owns connections: the link drops a few seconds after the proxy lets go, and stays up while another
  program or Windows uses the device. Services Windows keeps (such as HID) have no characteristics.
- Windows connects only to devices it has seen advertising or paired ("device not found" right after a start).
- Pairing accepts Just Works, passkey display and numeric comparison; passkey entry fails. Windows keeps the
  bond.
- Connect retries: an out-of-range device hits the 30 s limit (not retried). A link that fails in its first
  connection events (Unreachable, `ERROR_GEN_FAILURE`, `ERROR_DEVICE_NOT_AVAILABLE`, or down after discovery)
  is retried after `-connect-retry-delay` (doubling before each further retry), unless the attempt took over 5 s or
  the retry would start over 10 s after the first. Not found, access denied, cancelled, ATT errors and timeouts
  fail at once.
- Other programs' watchers keep the radio scanning during the scan pause. A stopped watcher is restarted
  (checked every 10 s, retried every 5 s).

### Installing

Start `btproxy.exe` from Explorer and it asks whether to install. You don't need administrator rights.

- Yes copies it to `%LOCALAPPDATA%\Programs\btproxy`, adds it to the Start menu and Installed apps, turns on
  Start with Windows and starts the copy. You can delete the download.
- No runs it from where it is. It won't ask again, because it saves an empty settings file. To install later, choose
  Install... from the tray icon.

It asks only on a first start, with no flags, no settings file and Start with Windows off. If nobody answers within a
minute, btproxy runs without installing, so a shortcut or task that starts it at logon never waits for long.

To update, start the new `btproxy.exe` and answer Yes. It closes the installed btproxy, replaces it and starts
it again. If you answer No, or the version isn't newer, the installed btproxy starts instead. A btproxy without a tray
icon has to be closed by hand first.

Windows Firewall keeps a rule per file, so it asks again for the installed copy. Allowing it takes administrator rights.

To uninstall, use Installed apps. If the [service](#windows-service) is installed, Windows asks for administrator
rights and the service goes too, for every user of the PC. Settings and logs stay. The service's settings replace the
tray's, as they do when you untick Run as a service.

`btproxy.exe -setup install` and `-setup uninstall` do the same from a prompt. Installing from a
prompt restarts btproxy only if it was running.

The service runs its own copy from `%ProgramFiles%\btproxy`, which only administrators can change.

### Windows service

btproxy runs from the tray while you are logged on, or as a Windows service, before anyone logs on and through
logoff. Tick **Run as a service** in the tray menu to switch: Windows asks for administrator rights, the service
starts with the tray's settings, and the tray then controls it. Untick it to go back; the tray takes the
service's settings with it.

While the service runs, the tray menu shows its status, starts and stops it, and opens its settings page and log.
Keep Start with Windows on for the tray to come back at logon; Quit closes the tray only.

From an elevated prompt, `btproxy.exe -service install` and `-service uninstall` do the same without the tray
(the release build shows the result in a message box). Install copies the settings file (`-config`, or yours)
to the service, refusing a file that does not read as settings, and uninstall copies the service's back there,
for the `-service-user` (or you) and SYSTEM only. The tray passes its own settings file and user, as the
administrator who answers the prompt may be someone else. Other flags given with install go on the service's
command line, except `-tray` and `-log-file`. Any user can read that command line (`sc qc btproxy`), so install
refuses `-encryption-key` and `-ui-password`: keep keys in the settings file. It also refuses
`-encryption-key-file`, `-ui-password-file` and `-status-file` outside `%ProgramData%\btproxy`, as the service runs
as SYSTEM and a user could turn such a path into a link to any file.

- Service `btproxy` ("btproxy Bluetooth proxy"), LocalSystem, automatic start (delayed), after the Bluetooth
  Support Service. After a failure it is restarted in 2 s, then 5 s, then 10 s for each further one within the
  hour. A restart from the settings page or Home Assistant stops it with an error and counts as one.
- The service runs a copy, `%ProgramFiles%\btproxy\btproxy-service.exe`, which only administrators may change:
  it runs as SYSTEM. When that copy differs from the `btproxy.exe` the tray runs, the tray menu shows **Update
  service to** the tray's version: Windows asks for administrator rights, the service is stopped, the copy replaced
  and the service started again, with its settings and flags kept. `btproxy.exe -service update` from an elevated
  prompt does the same. Install that fails removes the service again.
- Settings and log are in `%ProgramData%\btproxy` (`config.json`, `btproxy.log`), owned by administrators,
  limited to SYSTEM and administrators, and readable by the user who installed it (`-service-user` names
  another). That user may also start and stop it without administrator rights. Install refuses a
  `%ProgramData%\btproxy`, or a file in it, that another user owns, or a link.
- The settings page is on loopback with a token, as from the tray; the service leaves its address in
  `%ProgramData%\btproxy\ui` for the tray, and keeps it across restarts unless `-ui` sets one.
- Install adds a firewall rule `btproxy` for the program; uninstall removes it and the copy in
  `%ProgramFiles%`. The settings and log stay.

Tried on Windows 11: install and uninstall from the tray, scanning, connecting, reads and notifications from the
service (session 0), and starting and stopping it as the user who installed it. Not yet tried there: pairing,
connection parameters and sleep.

### Scheduled task

An alternative to the service, and the setup the passive scanning report above comes from
([#15](https://github.com/yuzi-co/btproxy/issues/15)): a task that starts btproxy at boot as SYSTEM.

In an elevated PowerShell, with `btproxy.exe` in the current directory:

```powershell
$dir = "$env:ProgramData\btproxy"
New-Item -ItemType Directory -Force $dir | Out-Null
icacls $dir /inheritance:r /grant:r 'SYSTEM:(OI)(CI)F' 'Administrators:(OI)(CI)F' | Out-Null
Copy-Item btproxy.exe $dir
$exe = "$dir\btproxy.exe"
$arg = "-tray=false -ui= -config `"$dir\config.json`" -log-file `"$dir\btproxy.log`""
Register-ScheduledTask btproxy -User SYSTEM -RunLevel Highest `
  -Action (New-ScheduledTaskAction -Execute $exe -Argument $arg) `
  -Trigger (New-ScheduledTaskTrigger -AtStartup) `
  -Settings (New-ScheduledTaskSettingsSet -ExecutionTimeLimit 0 -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries)
New-NetFirewallRule -DisplayName btproxy -Direction Inbound -Program $exe -Action Allow | Out-Null
Start-ScheduledTask btproxy
```

- Settings go in `%ProgramData%\btproxy\config.json`, written by hand (or copied from
  `%LOCALAPPDATA%\btproxy\config.json`); the `icacls` line keeps it, with any key in it, to SYSTEM and
  administrators. There is no tray to open the settings page, so `-ui=` turns it off; for a page, give `-ui` a fixed
  address and `-ui-password-file` a file in `%ProgramData%\btproxy`.
- Turn off Start with Windows in the tray first: a second btproxy on the same listen address cannot take the port.
- `Stop-ScheduledTask btproxy` stops it; `Unregister-ScheduledTask btproxy` and
  `Remove-NetFirewallRule -DisplayName btproxy` remove it.

## mDNS

btproxy advertises `_esphomelib._tcp` as `<name>.local` with ESPHome's TXT keys, plus `api_encryption` when it
has a key, so Home Assistant asks for it. Home Assistant uses `mac` as the unique id: an entry added by IP is
matched, not duplicated, and a new address is picked up once the connection is lost.

The responder is built in, IPv4 only. It announces at start and on address changes (checked every 30 s), sends
goodbyes on SIGINT/SIGTERM, answers with the querying interface's address and ignores other subnets. On a router
with VLANs use `-mdns-iface br-lan`. Without it, these are skipped (logged; if none would remain, all are
served):

- Windows: VPN and tunnel adapters by driver (TAP-Windows, OpenVPN, WireGuard, Wintun, Tailscale, ZeroTier,
  AnyConnect, GlobalProtect, Fortinet) or with no MAC. Hypervisor and container adapters (Hyper-V, VirtualBox,
  VMware, Docker, WSL), hypervisor MAC prefixes and locally administered MACs only without a default gateway.
- Linux: by name: `veth*`, `docker*`, `br-<12 hex>`, `podman*`, `cni*`, `flannel*`, `cali*`, `virbr*`, `vnet*`,
  `lxcbr*`, `lxdbr*`, `tun*`, `tap*`.

Port 5353 is shared with `umdns` and `avahi-daemon` (`SO_REUSEADDR`, `SO_REUSEPORT`); unicast to 5353 reaches
only one socket. Keep `-name` different from the host name, which `umdns` already answers for.

## Advertisements

The kernel backend always reads advertising reports from the kernel's HCI monitor, ignores `-raw-adverts`, and does
not start without the monitor. The next two paragraphs are about BlueZ.

With `-raw-adverts auto` (default) or `on`, advertising reports come from the kernel's HCI monitor (read-only,
like `btmon`, filtered to the `-adapter` controller), so Home Assistant gets the bytes from the air, including
AD types BlueZ does not parse and repeats it would drop. `auto` falls back to rebuilding from BlueZ's properties
when the socket cannot be opened, reading fails, or it is silent while BlueZ reports 30 advertisements; `on`
refuses to start without it. The log names the source. Rebuilt advertisements have a different field order and
`UUIDs` can include services learnt by connecting.

While the monitor works, the proxy ignores BlueZ device signals except for connected devices, and with
`--experimental` has `bluetoothd` stop reporting devices (unless the controller matches monitor patterns
itself), to save CPU. A fallback undoes both.

As on an ESP32, a scannable device's advertisement is held for its scan response and sent with it as one entry
(the response's RSSI), or alone after 200 ms or a new advertisement. Entries are capped at 62 bytes (whole AD
structures; first fragment of extended advertisements). Anonymous advertisements and reports without RSSI are
skipped.

With active discovery the controller's duplicate filter may report a device about once per scan. With the HCI
monitor the proxy also registers advertisement monitors during active scanning (on BlueZ this needs
`--experimental`), which turns the filter off. The monitor does not resolve private addresses: a bonded device using them shows under its
current random address unless the controller resolves it.

### Advertisement filter

`-adv-allow` and `-adv-deny` take comma-separated entries: an address (`AA:BB:CC:DD:EE:FF`), an OUI
(`58:2B:DB`) or prefix (`58:2B:*`), a service UUID in UUID lists or service data (`uuid:fe95`, 32-bit or
36-character), a manufacturer company id (`mfr:0x004c`, `mfr:76`), or a beacon: an iBeacon UUID, alone or with
major and minor (`ibeacon:e2c56db5-dffb-48d2-b060-d0f5a71096e0`, `ibeacon:<uuid>:1:2`), an Eddystone-UID
namespace or namespace and instance (`eddystone:` and 20 or 32 hex digits) or an AltBeacon id (`altbeacon:` and
40 hex digits). Deny wins; an empty allow list allows all.
`-adv-deny-random` drops private random addresses (random static and controller-resolved stay): most phones and
trackers, but also phone presence (iBeacon apps, Private BLE Device).

Only forwarding is filtered, not scan watchdogs or connections. Home Assistant connects through a proxy that
heard the device, so do not filter out devices that should connect through this one, such as bonded ones.

### BLE advertisements for ble_adv

With `-ble-adv`, the proxy also does what ESPHome's `ble_adv_proxy` component does for the
[ha-ble-adv](https://github.com/NicoIIT/ha-ble-adv) custom integration, which drives lamps and fans by sending
the packets their remote control would. It lists the component's `setup_svc_v0`, `adv_svc` and `adv_svc_v1`
services and its `ble_adv_proxy_name` sensor, puts the packets Home Assistant sends on air, and fires the
`esphome.ble_adv.raw_adv` event for the advertisements it hears, which the integration decodes.

- Kernel backend on Linux only, with `CAP_NET_RAW`. The proxy sends the LE advertising commands itself on a raw
  HCI socket, legacy or extended as the controller's feature list says. The kernel does not know about this
  advertising, so do not use it on an adapter that advertises for something else.
- Off by default: it lets any API client make the host transmit what it sends. Without an encryption key that is
  any host that can reach the API, and the proxy warns about it at start. Use it with a key.
- `-adv-allow` and `-adv-deny` filter what Home Assistant's Bluetooth integration gets, not the events: the
  ha-ble-adv integration has its own filters, which it sets through `setup_svc_v0`.
- Up to 16 packets wait to go on air, and when more arrive the oldest waiting one is dropped. One burst lasts
  at most 30 s.

## Encryption

Without a key the API is plaintext and has no authentication: any host that can reach the port can use the
proxy, including bonded devices, unpair devices and read its logs. The proxy logs a warning at start unless it
listens on loopback only. With a key, only Noise (Noise_NNpsk0_25519_ChaChaPoly_SHA256, as ESPHome) clients are
accepted. The key is 32 random bytes in base64 (`head -c 32 /dev/urandom | base64`):

- `-encryption-key-file /etc/btproxy.key`: preferred; make it root-readable only
  (`(umask 077; head -c 32 /dev/urandom | base64 > /etc/btproxy.key)`).
- `-encryption-key <key>`: visible to local users in `ps`.
- `$BTPROXY_ENCRYPTION_KEY`: used only when neither flag is set.

Both flags, or an invalid key, stop the proxy at start. See [contrib](contrib) for the init script and unit.
Home Assistant asks for the key during setup, or on reauthentication for a proxy added without one. A wrong key
shows as "Handshake MAC failure".

### Key set by Home Assistant

With `-encryption-provision`, Home Assistant sets the key itself, as it does for an ESPHome device with
`api: encryption:` but no key in its YAML. While the proxy has no key, it tells Home Assistant it can take one.
Home Assistant then connects with the well-known all-zeros key, which keeps the new key from anyone listening on
the network but proves nothing about who sends it, and sends a random key. The proxy saves it to
`-encryption-key-file`, or to the settings file if no key file is named, and restarts with encryption about a second
later. Home Assistant reconnects with the key, which it keeps in its ESPHome entry.

- Off by default. Without it the proxy claims no encryption support while it has no key, so Home Assistant does
  not try.
- With a key, a client that has it can replace it, or clear it with an empty one, which Home Assistant does when
  it removes an entry whose key it generated. The proxy then restarts without encryption.
- A key given by `-encryption-key` on the command line or by `$BTPROXY_ENCRYPTION_KEY` stays fixed, like a key in
  ESPHome's YAML: the proxy logs a warning at start and refuses changes.
- It needs somewhere to save the key, `-encryption-key-file` (which need not exist yet) or a settings file, and
  stops at start without one.
- Keys sent in plaintext are refused. ESPHome still takes them there until 2027.2.
- Until Home Assistant connects, the API is as open as without a key, so anyone on the network who gets there
  first can set a key of their own. Use it on a network you trust, and check that Home Assistant's entry works
  afterwards.
- Other clients, such as `aioesphomeapi` scripts, need the key afterwards: read it from the key file or the
  settings file.

## Scanning

Home Assistant can switch `-scan-mode` at run time. Reported states carry the mode in use (active when passive
is unavailable): running (also during a connect's pause), idle (no subscriber) or failed (retried every 5 s, also
when the adapter is lost). On BlueZ the pause reports idle, failed is retried every 10 s, and an adapter that is off
and cannot be powered on reports stopped.

Passive scanning uses advertisement monitors, which need kernel 5.10+; without them the kernel backend scans actively.
On BlueZ they also need BlueZ 5.56+ and `bluetoothd --experimental` (`-E`); otherwise the proxy scans actively and retries passive after a `bluetoothd` restart. If BlueZ drops monitors
it had accepted, the proxy scans actively for a minute and tries again, waiting longer each time up to 30 minutes.
Active scanning without monitors can cost most of the advertisements with the HCI monitor, since the controller then
filters duplicates: the `scan_setting` sensor shows it. OpenWrt's
`bluez-daemon` starts `bluetoothd -n`: change `/etc/init.d/bluetoothd` to
`procd_set_param command "$PROG" -n -E` (also enables `ConnectDevice`) and list it in `/etc/sysupgrade.conf`;
a package upgrade overwrites it.

Passive scanning has no scan responses. On BlueZ without the HCI monitor it also:

- sees only advertisements matching three monitors (BlueZ 5.66 overflows with over 7 patterns): common Flags,
  common manufacturer ids (Apple, Microsoft, Samsung, Google, Ruuvi, Govee, SwitchBot) and common service data
  (Xiaomi, BTHome, SwitchBot, environmental sensing, Google, Tile);
- reports a device only when its content changes or RSSI moves 8 dB, so prefer active for presence.

With the monitor it sees every report, unless the controller filters monitor patterns itself (Microsoft HCI
extension on some Intel and Realtek). Kernel 5.15 turns the duplicate filter off for passive scans, 6.x does not.

### Hangs and recovery

The kernel backend restarts discovery after `-stall-timeout` without an advertisement, then power-cycles the adapter
and, with `-usb-reset`, resets its USB device, waiting longer between tries up to 30 minutes. It does the same when a
management command times out or scanning cannot be set up, and sets the adapter up again when it comes back or something
powers it off. While a device is connected it only restarts discovery, which keeps the connection, unless commands are
failing. It checks in passive mode too. The rest of this section is about BlueZ.

`bluetoothd` can hang while keeping its D-Bus name (BlueZ 5.66 with an RTL8761B: several times a night). The
proxy detects it by: D-Bus calls timing out after 10 s (disconnects after 30 s; GATT, connect and pair have their
own 30 s limits), a health-check property read every minute, and in active mode no advertisement for
`-stall-timeout` (which restarts discovery). A controller with wedged firmware can leave `bluetoothd` answering
but refusing to power the adapter on or to start scanning; each minute of that counts as a stall too, except for an
rfkill block, which none of the steps below lifts.

From the second stall or timeout, each within 10 minutes of the previous (and, without the HCI monitor, no
advertisement in between), every further one takes the next step:

1. Power-cycle the adapter through BlueZ. If `bluetoothd` does not answer, this goes straight to step 2. If it
   answers with an error (the controller refused, as an Intel Wireless-AC 3168 with wedged firmware does with
   `Busy`), a `bluetoothd` restart cannot help, so with `-usb-reset` this goes straight to step 3.
2. Run `-bluetoothd-restart` via `/bin/sh -c`, killed after 30 s; the contrib scripts set it.
3. With `-usb-reset`, reset the adapter's USB device: the driver sets the adapter up again, loading its firmware
   if it uses any.

Each step runs at most every 10 minutes and logs a warning, and none runs during a connect. All of them drop the
connections. Without a step left the proxy keeps retrying and reporting failed. After a restart, adapter loss or
power-off, it reports connections dropped, powers the adapter on, resumes scanning and registers the agent again.

`-usb-reset` is off by default: a reset that fails can lose the adapter until it is plugged in again. It needs
write access to `/dev/bus/usb`, which the Docker example does not give.

### Scan pause and connect retries

With `-scan-pause-on-connect`, from the connect call until the link's first exchange (MTU) or failure, the kernel
backend stops discovery and removes its advertisement monitor, and waits up to 2 s for that before connecting anyway.
Connects take at most 30 s, so the pause does too. Without `-scan-pause-on-connect` it still stops discovery during a
connect, and keeps only the monitor. Pairing does not pause scanning.

On BlueZ and Windows the pause lasts from the connect call until services are resolved or it fails, and the proxy
reports idle meanwhile. Overlapping connects share one pause, capped at 60 s. On BlueZ it cannot stop scanning the
kernel does for another pending connect or a `bluetoothd` auto-reconnect. Without the pause the kernel resumes
scanning once the link is up; with an RTL8761B about half the connects then failed with HCI reason 0x3e.

On a router the stick also shares the air with the router's own 2.4 GHz Wi-Fi. On a test router with an RTL8761B a
single attempt succeeded about 30% of the time, 45% with the Bluetooth channels under the router's Wi-Fi left out
by hand, which [`-avoid-wifi`](#wi-fi-next-to-the-adapter) now does. With retries a connect succeeded 45% of the time at two retries and 56% at four. Retrying a link that
dropped before its services resolved as well took it from 39 of 60 connects to 51 of 60, in alternating runs on
the same evening. Moving the stick away from the antennas with a USB extension cable is worth trying, though that
has not been measured.

Failed connects are retried, still paused, up to `-connect-retries` times, and a retried connect logs
`connected after retries`. The first retry waits `-connect-retry-delay` (1 s by default) and each further one
twice the previous (2 s, 4 s...), so that a device which drops a burst of attempts, or resets under one, gets a
breather, and no retry starts more than 10 s after the first attempt. The kernel backend retries HCI reason 0x3e
and a link lost before that first exchange, however long the attempt took within those 10 s. Other errors,
timeouts included, are not retried: another attempt would not change them.

On BlueZ, connects that fail within about half a second (`le-connection-abort-by-local`, or an error without
message) are retried the same way, and so is a link that comes up and drops before its services are resolved,
usually a few seconds later. Not retried: those radio errors after 3 s, other errors, withdrawn connects, and retries
more than 10 s after the first attempt.

A bonded device can also cause 0x3e on every attempt by ignoring other adapters: see
[Bonded devices](#bonded-devices).

### Wi-Fi next to the adapter

With `-avoid-wifi`, the proxy sends the HCI command LE Set Host Channel Classification on a raw socket, so the
controller leaves the BLE data channels that overlap the given Wi-Fi channels out of the connections it makes. Give
the Wi-Fi channel, such as `6`, taken as 20 MHz wide, or its centre frequency and width in MHz as `iw dev` prints
them (`center1`, `width`), such as `2447/40` for channel 6 with the secondary channel above. Several are
comma-separated. Channel 6 at 20 MHz takes out data channels 11 to 20 of the 37.

- The controller forgets the setting whenever it resets, which it does each time it powers on, so the proxy sends
  it again after each power-on. It logs `avoiding BLE data channels` with the channels.
- Advertising channels 37 to 39 are not affected, so neither is scanning nor the connect request itself: only the
  channels a connection hops over once it is made.
- Not every controller has the command. The log then says `BLE data channels not avoided`.
- Without the flag, the proxy marks every channel usable, in case an earlier run left its setting on a controller
  that stayed powered.
- Linux only, and it needs `CAP_NET_RAW`. Windows gives no access to raw HCI commands.

On OpenWrt, `option avoid_wifi 'auto'` reads the 2.4 GHz channel when the service starts: from the wireless
settings, or from `iw dev` where the radio's channel is `auto`. A 40 MHz channel's secondary is taken to be where
OpenWrt puts it, above for channels 1 to 7 and below for the rest. Applying the wireless settings (LuCI, or
`reload_config`) reloads the service, which restarts it if the channel changed. A radio on `auto` can still move
later without that, until the next restart.

## Connection parameters

Integrations can request other parameters on a live connection (aioesphomeapi
`bluetooth_device_set_connection_params`).

- Linux: the proxy sends HCI LE Connection Update on a raw socket (like `hcitool lecup`) and answers on Command
  Status. Needs `CAP_NET_RAW`; without it, or if the controller refuses, Home Assistant gets error 0x85, and a
  device not connected through the proxy gets -1.
- Windows 11 (build 22000+): one of three presets, reported by build 26300 as ThroughputOptimized 15 ms,
  Balanced 30 to 60 ms, PowerOptimized 90 to 180 ms (latency 0, timeouts 2, 4, 6 s). The proxy picks the preset
  overlapping the request, else the nearest on a log scale. It holds until the next request or disconnect, and
  Windows weighs it against other apps. Not offered on Windows 10.

### Holding parameters

A device may ask for other parameters right after it connects, and the kernel grants what is within the Core
spec's limits without asking anyone. Some older controllers cannot keep up at the interval a device asks for: an
Intel Wireless 3160 (Bluetooth 4.0) lost received data within minutes at the 40 ms a device streaming bursts of
250-byte notifications asked for, until the kernel dropped the link, while the same link held at 7.5 ms ran
clean. `-conn-interval` sets the proxy's parameters on each connection instead. It is off by default.

```sh
btproxy -conn-interval 7.5ms                                         # every device
btproxy -conn-interval 7.5ms-15ms -conn-devices AA:BB:CC:DD:EE:FF    # one device, the controller picks
```

- `-conn-interval` is an interval such as `7.5ms`, or a range such as `7.5ms-15ms` for the controller to choose
  from, in steps of 1.25 ms from 7.5 ms to 4 s. `-conn-latency` (default 0) is how many connection events the
  device may skip, up to 499. `-conn-supervision-timeout` (default `4s`) is how long the link may go without a
  packet, in steps of 10 ms from 100 ms to 32 s, and must be more than twice the longest interval times 1 + latency.
  `-conn-devices` limits it to some devices, as MACs or prefixes written as for the
  [advertisement filter](#advertisement-filter).
- Linux: once connected, the proxy waits up to 2 s for the device's own request, then sends LE Connection Update
  as for a request from Home Assistant. It watches the connection's LE Connection Update Complete events, on a raw
  socket of its own that drops the advertising reports in the kernel, and sets its parameters again whenever they
  report others, so a device that asks again later does not undo them. The log says `holding connection
  parameters`, then `connection parameters in effect` with what the controller reports, and `connection parameters
  changed, setting them again` with what the device set. After five sends within a minute, because the device keeps
  taking its parameters back or the controller keeps refusing, the proxy leaves that connection alone with a
  warning. Needs `CAP_NET_RAW`.
- Windows 11: one request for the nearest preset, as for Home Assistant's requests. Windows 10 has no presets, so
  the proxy warns at start and leaves the connections alone.
- A request from Home Assistant on a held connection takes it over: the proxy stops holding that connection.
- A short interval costs the device battery, and the adapter air time it shares with its other connections and
  scanning.

## Notes

- Characteristic handles are reported as value handles, as on an ESP32, so Home Assistant's GATT cache works
  across proxies.
- CCCD writes turn notifications on and off through BlueZ or Windows, and the kernel backend writes the CCCD itself;
  cache clearing keeps bonds.
- Connecting does not depend on the proxy's scan, so it works in passive mode and during the pause.
- Home Assistant tells Bluetooth proxies apart by their Bluetooth address. Some controllers, such as the nRF
  radio in MikroTik's hAP be3 Media, have no public address and read `00:00:00:00:00:00`; two such proxies would
  collide, so give each its own with `-bt-mac`. btproxy warns at start when an adapter has no address.
- At most 16 API clients, and 4 from one address: a fifth from the same address takes the place of that
  address's oldest client, so Home Assistant reconnecting after a network drop is not refused for its own dead
  connections. When all 16 slots are taken, a new connection takes the place of the oldest client that has not
  set up yet (with encryption, finished the handshake; without, sent Hello), and is refused if there is none.
  With encryption this keeps connections without the key from locking Home Assistant out. Without it, any host
  can still take the slots, as it can use the proxy: an IPv6 host has addresses to spare. A client has 5 s to
  send Hello or, with encryption, to finish the handshake, and then 30 s for Hello. After that, dead clients are
  found with TCP keepalive (30 s idle, 3 probes 10 s apart); there is no idle timeout.
- Each client has a 256-message send queue. Advertisements and log lines are dropped once it is half full;
  anything else finding it full closes the client, as does a write over 10 s.
- GATT requests wait in a queue per connection, of at most 256 requests and 1 MiB of write data; one over that
  fails with a GATT error. A client with 32 device or connection parameter requests running is closed.
- A client's disconnect waits, for up to 5 s, until the GATT requests queued on the connection before it have
  run, as an ESP32 proxy handles a client's messages in order: writes sent just before a disconnect still reach
  the device. The kernel backend also lets written data leave for the adapter before it drops the link. When the
  last client leaves, connections are dropped without waiting for queued requests.

## Logs

Logs go to stderr (`-debug` for debug lines), or a file on Windows without a console. API clients that subscribe
get every line at the level they ask for, even below `-debug`, formatted like ESPHome's logger with the Go file
and line as tag: `[I][server:269]: connected addr=AA:BB:CC:DD:EE:01 mtu=247`. `dump_config` adds one CONFIG
line with the settings. A slow client misses lines and then gets a warning with the count.

## Sensors

Diagnostic entities, sent on subscribe, every 60 s and on each connection made, ended or failed. Counters reset
at start. Entity keys are hashes of the object ids, stable across versions.

| Object id | Unit | What |
|---|---|---|
| `uptime` | s | time since the proxy started |
| `connection_attempts` | | connects handed to the Bluetooth stack (not those refused for want of a free slot) |
| `connections_made` | | of which connected |
| `connection_success_rate` | % | share of the last 20 attempts that connected; unknown before the first |
| `advertisement_rate` | adv/s | advertisements received, averaged over the last 60 s |
| `advertisements_dropped` | | advertisements not sent to a client that fell behind, counted per client |
| `active_connections` | | established connections |
| `free_connection_slots` | | of `-connections` |
| `bluetoothd_restarts` | | restarts by the watchdog (`-bluetoothd-restart`); bluez backend only |
| `adapter_recoveries` | | power cycles and USB resets by the watchdog; Linux only |
| `memory` | MiB | resident memory, from `/proc/self/statm`; Linux only |

These report health. A change of the Bluetooth stack's state is sent at once, so an automation can alert on it.

| Object id | Kind | What |
|---|---|---|
| `bluetooth_stack` | binary sensor | on while the stack works, also while scanning is idle, paused or switched off; off when the scanner has failed or the adapter is off |
| `adapter_address` | text | the adapter's Bluetooth address |
| `advertisement_source` | text | `HCI monitor` or `Rebuilt from BlueZ`; Linux only |
| `scan_setting` | text | `Passive`, `Active` or `Active, passive unavailable`; Linux only |
| `last_problem` | text | the latest warning or error logged, cut to 255 characters, or `none`; the warning about an unencrypted API does not count |

### Controls

These apply to one adapter, except that a restart restarts the whole proxy.

- **Scanning** (switch): stops and starts scanning. It is on after every start of the proxy. Home Assistant connects
  through a proxy that heard the device recently, so with scanning off it stops choosing this one once the device's
  advertisements age. Existing connections stay up.
- **Restart proxy** (button): drops the connections, waiting at most 5 s, and restarts as the settings page does.
- **Restart Bluetooth stack** (button): BlueZ only. Runs `-bluetoothd-restart`, and is only offered when that is set. It is
  refused within a minute of the last restart, and holds off the watchdog's next restart for 10 minutes.

The buttons are disabled by default in Home Assistant. Without an [encryption](#encryption) key any host that can
reach the API can use them, as it can the rest of the API. Do not press Restart proxy from an automation that
triggers on the proxy's own problems: that can restart it in a loop.

### Updates

A Firmware update entity shows the installed version and the latest release, with a link to its notes and the
command that upgrades this install, such as `sudo apt update && sudo apt install --only-upgrade btproxy`. Where "latest" comes from:

- Windows: GitHub's releases API, 2 minutes after start and then daily, hourly until a check has succeeded. The
  request sends `btproxy/<version>` as its user agent and nothing else about the proxy.
- Debian, Ubuntu and Raspberry Pi OS: the list of btproxy's apt repository that the last `apt update` downloaded,
  read every hour. The proxy makes no request of its own, so the entity knows a release once `apt update` has run.
- OpenWrt 24.10 and older, with btproxy's feed set up: the feed's list from the last `opkg update`, the same
  way. OpenWrt keeps that list in RAM, so after a reboot the entity is unknown until `opkg update` runs again.
- Elsewhere there is no entity: OpenWrt 25.12 (apk keeps its index in a binary format), Fedora, Docker, an archive
  or `go install`, and builds without a version.

Refreshing the entity in Home Assistant checks at once, at most once a minute. Home Assistant shows an Install
button on every device's update entity, but the proxy cannot install itself: pressing it only logs the upgrade
command. `-update-check=false` removes the entity, and on Windows the request to GitHub.

## Bonded devices

Devices that need an encrypted link must be bonded with the proxy's adapter. Home
Assistant can pair a connected device through the proxy (`bluetooth_device_pair`); an already paired device is
reported paired.

Pairing can also happen without that request. When a device refuses a read or write for lack of encryption, the kernel
backend encrypts the link, and the kernel pairs if there is no key yet. BlueZ's own ATT code raises security the same
way, though that has not been tested here. All of this is Just Works pairing:

- Nothing is compared or typed, so it does not protect against someone who is in radio range during pairing and
  intercepts it. Once bonded, the link is encrypted with that key.
- Any client that can reach the API can trigger it, by connecting and reading such a characteristic. A device that
  accepts pairing only in pairing mode limits that to when you put it there. See [Encryption](#encryption) for the API.
- A device that insists on a passkey or numeric comparison does not pair.

The kernel backend pairs as NoInputNoOutput, confirms Just Works pairing itself, and keeps keys readable by its user
only, in `-bond-dir` (an absolute path, set in the settings file or on the command line), in
`bonds-<adapter address>.json`. It keeps them per adapter address, as BlueZ does.

On BlueZ the proxy registers a NoInputNoOutput agent and asks to be the default. It confirms Just Works pairing
and service authorization only for devices connected through it and refuses PIN and passkey entry. If another
program is the default agent, the proxy uses its own for the pairings it starts and logs a warning.
`-agent=false` skips it; BlueZ still pairs devices that need no confirmation. Unpairing calls
`Adapter1.RemoveDevice`, which also drops the connection and cached services; unpairing an unknown device
succeeds.

On BlueZ, to pair outside Home Assistant, use `bluetoothctl`, or move a bond: stop `bluetoothd` on both machines (it
rewrites `info` on exit), copy `/var/lib/bluetooth/<adapter MAC>/<device MAC>/` to the new adapter's directory,
start `bluetoothd`. Bonds belong to an adapter address, so this only works for the same adapter (such as the same
stick in another machine). A device can be bonded to several adapters, each paired while it is in pairing mode.

On a PC that boots both Linux and Windows, both share the adapter's address, so pairing a device under one system
leaves the other with a key the device no longer accepts. On Windows the connect then fails with `link lost while
connecting`, or the first notification request with `device unreachable`, and btproxy logs a warning about a
possibly stale key. [docs/dual-boot-pairing.md](docs/dual-boot-pairing.md) shows how to copy the key across.

A bonded device may ignore every other adapter, which then sees HCI reason 0x3e on every connect, whatever the signal.
A Tion Breezer 4S did, on one test: 52 of 52 links failed from a Raspberry Pi at -39 to -52 dBm, and all 9 worked once
the Pi's adapter had the bonded adapter's address and key. It only accepted a new adapter in pairing mode, which
showed in its advertisements as flags `0x06` instead of `0x04`, and it kept its existing bond.

## Test

```sh
go test ./...                       # the Linux backends and mDNS socket tests need GOOS=linux (or a Linux container)
go run ./cmd/btproxy -backend fake -listen 127.0.0.1:16053 &
python -m venv .venv && .venv/bin/pip install aioesphomeapi
.venv/bin/python test/e2e.py 127.0.0.1 16053
# encrypted: start btproxy with -encryption-key-file k (a test key), then
.venv/bin/python test/e2e.py 127.0.0.1 16053 "$(cat k)"
```

Profiling: build with `-tags pprof` and without `-s -w`. The proxy serves Go's profiler on `127.0.0.1:6060`;
reach it over an SSH tunnel (`ssh -L 16060:127.0.0.1:6060 root@router`) and run
`go tool pprof -seconds 120 http://127.0.0.1:16060/debug/pprof/profile`
with the unstripped binary.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). Report security problems as described in [SECURITY.md](SECURITY.md).

## License

[MIT](LICENSE). The API definitions in [proto](proto) come from ESPHome, also under
[MIT](proto/LICENSE).
