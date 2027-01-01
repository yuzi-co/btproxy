# Shared by the OpenWrt container tests, which source it once $version is set. $name must hold the router container
# before boot_router or run() is called. A script that wants the router's log on a failure sets log_tail to the
# command that prints it, after sourcing.

# Each command gets this long, so a hang fails with the command that hung instead of blocking the job.
limit=180

abspath() { (cd "$1" && { pwd -W 2>/dev/null || pwd; }); } # pwd -W: the path Docker needs under Git Bash

# The package manager of this OpenWrt version and its verbs: opkg up to 24.10, apk from 25.12. A package file from
# the build carries no signature, which apk has to be told to accept; a package by name comes from a feed and keeps
# its check.
case $version in
24.*|23.*)
	pkg=opkg
	ext=ipk
	install_cmd='opkg install'
	add_cmd='opkg install'
	remove_cmd='opkg remove'
	;;
*)
	pkg=apk
	ext=apk
	install_cmd='apk add --allow-untrusted'
	add_cmd='apk add'
	remove_cmd='apk del'
	;;
esac

# Runs a package manager command in the router, trying it again up to twice if it stalls: a download from OpenWrt's
# servers now and then hangs without failing, and holds the job until run()'s limit ends it. A command still busy
# after $pkg_limit seconds is killed, with the package managers and downloaders it started. Only a stall, or a
# download that wget gave up on as a network failure (its exit status 4), is tried again; a command that fails
# otherwise keeps its status. OpenWrt's busybox has no timeout applet, hence the watchdog.
pkg_limit=90
pkg_run() {
	for attempt in 1 2 3; do
		run "rm -f /tmp/pkg-stalled
			( $1 ) >/tmp/pkg-out 2>/tmp/pkg-err & p=\$!
			( sleep $pkg_limit; touch /tmp/pkg-stalled; kill \$p; killall -q opkg apk wget uclient-fetch ) 2>/dev/null & w=\$!
			wait \$p; rc=\$?
			kill \$w 2>/dev/null
			cat /tmp/pkg-out; cat /tmp/pkg-err >&2
			exit \$rc" && return 0
		pkg_rc=$?
		if run '[ -e /tmp/pkg-stalled ]'; then
			echo "notice ($version): stalled after $pkg_limit s, attempt $attempt: $1" >&3
		elif run "grep -qE 'wget: exited with error 4|wget returned 4' /tmp/pkg-out /tmp/pkg-err"; then
			echo "notice ($version): download failed, attempt $attempt: $1" >&3
		else
			return $pkg_rc
		fi
	done
	return $pkg_rc
}

# Each runs the package manager in the router, through pkg_run(), and returns its status.
pkg_update() { pkg_run "$pkg update"; }
pkg_install() { pkg_run "$install_cmd $*"; } # package files
pkg_add() { pkg_run "$add_cmd $*"; }         # packages by name, from a feed
pkg_remove() { run "$remove_cmd $*"; }
pkg_installed() {
	if [ "$pkg" = opkg ]; then
		run "opkg status $1 | grep -q 'Status: install'"
	else
		run "apk info -e $1 >/dev/null"
	fi
}

# GNU timeout, which macOS has only as gtimeout from Homebrew's coreutils. Without it the commands run untimed, and a
# hang blocks until the CI job's own limit.
if command -v timeout >/dev/null 2>&1; then
	timeout_cmd=timeout
elif command -v gtimeout >/dev/null 2>&1; then
	timeout_cmd=gtimeout
else
	timeout_cmd=
	echo "notice: no timeout command, so a hung command blocks until the job's own limit" >&2
fi

# Runs a Docker command, killed after the number of seconds given first when the host has a timeout command.
timed() {
	if [ -n "$timeout_cmd" ]; then
		MSYS_NO_PATHCONV=1 "$timeout_cmd" -k 10 "$@"
	else
		shift
		MSYS_NO_PATHCONV=1 "$@"
	fi
}

# Messages go to the script's own stderr, kept as fd 3, since callers often send a command's output to /dev/null or
# capture it together with stderr.
exec 3>&2
fail() {
	echo "FAIL ($version): $*" >&3
	[ -z "${log_tail:-}" ] || timed 30 docker exec "$name" sh -c "$log_tail" >&3 2>&3 || true
	exit 1
}

# Runs a command in the router. A timeout ends the script rather than counting as a failure the caller may tolerate:
# docker exec does not pass the signal on, so the hung command keeps running in the container, and nothing after it
# can be trusted.
run() {
	run_rc=0
	timed "$limit" docker exec "$name" sh -c "$1" || run_rc=$?
	if [ $run_rc -eq 124 ]; then
		diagnose
		fail "timed out after $limit s: $1"
	fi
	return $run_rc
}

# Runs a command in the router every half second until it succeeds, for up to the number of seconds given first, in
# place of a fixed sleep before checking what a service does. Returns 1 if the command never succeeded; callers that
# check the outcome themselves next ignore that.
wait_until() {
	wait_tries=$(($1 * 2))
	until run "$2" >/dev/null 2>&1; do
		wait_tries=$((wait_tries - 1))
		[ "$wait_tries" -gt 0 ] || return 1
		sleep 0.5
	done
}

# Says, after a timeout, whether the container still answers at all and what runs in it: the upgrade test has hung
# in logread after the package upgrade on CI, with nothing to tell a stuck docker exec from a stuck logd.
diagnose() {
	timed 15 docker inspect -f 'diag: container {{.State.Status}}, pid {{.State.Pid}}' "$name" >&3 2>&3 || true
	if timed 15 docker exec "$name" true >/dev/null 2>&1; then
		echo "diag: docker exec answers; processes (pid comm state ppid):" >&3
		timed 15 docker exec "$name" sh -c 'for s in /proc/[0-9]*/stat; do cut -d" " -f1-4 "$s"; done' >&3 2>&3 || true
		echo "diag: ubus log object:" >&3
		timed 15 docker exec "$name" ubus call log read '{"lines":3}' >&3 2>&3 || echo "diag: ubus log read failed or hung" >&3
		# Where procd and logd are blocked, and what they hold open: logd stopped answering ubus in the hangs seen
		# so far, with a btproxy zombie that procd had not reaped.
		timed 15 docker exec "$name" sh -c 'for p in 1 $(pidof logd) $(pidof ubusd); do
			echo "diag: pid $p $(cat /proc/$p/comm) wchan $(cat /proc/$p/wchan) stack:"; cat /proc/$p/stack
			ls -l /proc/$p/fd | sed "s/^.* \([0-9]* ->\)/  \1/"; done
			echo "diag: unix sockets:"; cat /proc/net/unix' >&3 2>&3 || true
	else
		echo "diag: docker exec itself does not answer" >&3
	fi
}

# Starts the router container $name under procd, with the docker run options given (the package mounts), and waits
# for it to boot. /proc/kmsg is masked first: a privileged container shares the host's kernel log, and logd blocked
# for good in reading it (wchan syslog_print) when something else drained it between logd's poll and its read. logd
# then stopped draining /dev/log and answering logread, and procd blocked writing services' stderr to it, which hung
# these tests now and then. The tests need no kernel log.
#
# The router's own network and firewall services take over eth0 and block the way out: stop them, and give back the
# address Docker assigned. The loopback comes up too, for a server a test runs inside the router.
boot_router() {
	# A local copy of what the tests install from OpenWrt's feeds, see openwrt_mirror.sh.
	mirror=
	if [ -n "${OPENWRT_MIRROR:-}" ] && [ -e "$OPENWRT_MIRROR/$version/complete" ]; then
		mirror=$(abspath "$OPENWRT_MIRROR/$version")
	fi
	MSYS_NO_PATHCONV=1 docker run -d --rm --name "$name" --privileged --tmpfs /tmp ${mirror:+-v "$mirror:/mirror:ro"} "$@" \
		"openwrt/rootfs:x86_64-$version" /bin/sh -c 'mount --bind /dev/null /proc/kmsg && exec /sbin/init' >/dev/null
	for _ in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15; do
		run 'logread 2>/dev/null | grep -q "init complete"' && break
		sleep 2
	done
	ip=$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}/{{.IPPrefixLen}}{{end}}' "$name")
	gateway=$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.Gateway}}{{end}}' "$name")
	run '/etc/init.d/network stop; /etc/init.d/firewall stop; fw4 -q flush' >/dev/null 2>&1 || true
	sleep 1
	run "ip link set lo up; ip addr add 127.0.0.1/8 dev lo 2>/dev/null
		ip link set eth0 up; ip addr flush dev eth0; ip addr add $ip dev eth0; ip route replace default via $gateway"
	run 'mkdir -p /var/lock' # the package managers lock there, and the container boots without it
	# downloads.openwrt.org answers 503 for the files of end-of-life releases (22.03 and 23.05 since 2026-11-29);
	# archive.openwrt.org has them.
	case $version in
	1* | 2[0-3].*) run 'sed -i "s#://downloads.openwrt.org/#://archive.openwrt.org/#" /etc/opkg/distfeeds.conf' ;;
	esac
	if [ -n "$mirror" ]; then
		run 'sed -i "s#^src/gz \([^ ]*\) .*#src/gz \1 file:///mirror/\1#" /etc/opkg/distfeeds.conf'
		echo "notice ($version): OpenWrt's feeds from the local mirror" >&3
	fi
}

# Stops the router, if one was started.
stop_router() { [ -z "${name:-}" ] || timed 30 docker stop -t 1 "$name" >/dev/null 2>&1 || true; }
