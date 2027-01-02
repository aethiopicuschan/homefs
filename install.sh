#!/usr/bin/env bash
# HomeFS installer.
#
#   curl -fsSL https://github.com/aethiopicuschan/homefs/releases/latest/download/install.sh | bash
#
# It asks what to do: set HomeFS up as a systemd service, install only the
# binary, update an existing installation, or uninstall it. Everything it
# downloads comes from the GitHub release this script belongs to and is
# checked against that release's checksums.txt. It changes nothing before you
# confirm. The questions are read from the terminal (/dev/tty), so the script
# works when piped into bash.
#
# Environment:
#   HOMEFS_VERSION  release to install (e.g. v1.2.3) instead of the one this
#                   script belongs to (or, outside a release, the latest one).
#                   Set it for bash: curl -fsSL ... | HOMEFS_VERSION=v1.2.3 bash

# Everything is inside main, which runs only once the whole script has been
# downloaded: a connection that drops halfway runs nothing.
main() {
	set -euo pipefail
	umask 022
	# useradd is in /usr/sbin, which is not in the PATH of ordinary users on
	# Debian.
	PATH="$PATH:/usr/sbin:/sbin"

	local repo="aethiopicuschan/homefs"
	# Replaced with the release tag when the release is built.
	local release_version="__HOMEFS_RELEASE_VERSION__"

	local bin="/usr/local/bin/homefs"
	local config_dir="/etc/homefs"
	local config="$config_dir/config.toml"
	local data_dir="/var/lib/homefs"
	local unit_dir="/etc/systemd/system"
	local units=(homefs.service homefs-update.service homefs-update.path)

	# Messages in Japanese for a Japanese locale, English otherwise.
	local lang_ja=false
	case "${LC_ALL:-${LC_MESSAGES:-${LANG:-}}}" in
	ja*) lang_ja=true ;;
	esac

	# --- Output and questions ------------------------------------------------

	# msg EN JA prints the message for the current locale.
	msg() {
		if [[ $lang_ja == true ]]; then
			printf '%s' "$2"
		else
			printf '%s' "$1"
		fi
	}

	local bold="" dim="" red="" green="" yellow="" reset=""
	if [[ -t 1 && -z ${NO_COLOR:-} ]]; then
		bold=$'\033[1m' dim=$'\033[2m' red=$'\033[31m' green=$'\033[32m' yellow=$'\033[33m' reset=$'\033[0m'
	fi
	info() { printf '%s\n' "$*"; }
	step() { printf '%s==>%s %s\n' "$bold" "$reset" "$*"; }
	ok() { printf '%s✓%s %s\n' "$green" "$reset" "$*"; }
	warn() { printf '%s!%s %s\n' "$yellow" "$reset" "$*" >&2; }
	die() {
		printf '%s%s%s %s\n' "$red" "$(msg 'error:' 'エラー:')" "$reset" "$*" >&2
		exit 1
	}

	# The script itself comes from standard input with curl | bash, so the
	# answers are read from the terminal.
	if ! { : </dev/tty; } 2>/dev/null; then
		die "$(msg 'this installer asks questions and needs a terminal. Download it and run "bash install.sh" in a terminal.' \
			'このインストーラは質問に答えながら進むため、端末が必要です。ダウンロードして端末で "bash install.sh" を実行してください。')"
	fi

	# ask PROMPT DEFAULT prints the answer, or DEFAULT for an empty answer.
	ask() {
		local answer
		printf '%s%s%s ' "$bold" "$1" "$reset" >/dev/tty
		[[ -n $2 ]] && printf '%s[%s]%s ' "$dim" "$2" "$reset" >/dev/tty
		IFS= read -r answer </dev/tty || die "$(msg 'no answer' '入力がありません')"
		printf '%s' "${answer:-$2}"
	}

	# confirm PROMPT DEFAULT(y|n) succeeds for yes.
	confirm() {
		local answer hint="y/N"
		[[ $2 == y ]] && hint="Y/n"
		while true; do
			# die in ask only leaves the command substitution, and callers
			# use confirm in a condition, where set -e does not apply.
			answer=$(ask "$1 ($hint)" "") || exit 1
			case "${answer:-$2}" in
			[Yy] | [Yy][Ee][Ss]) return 0 ;;
			[Nn] | [Nn][Oo]) return 1 ;;
			esac
		done
	}

	# --- Requirements --------------------------------------------------------

	[[ $(uname -s) == Linux ]] || die "$(msg 'HomeFS runs on Linux only.' 'HomeFS は Linux 専用です。')"

	local arch
	case "$(uname -m)" in
	x86_64 | amd64) arch=amd64 ;;
	aarch64 | arm64) arch=arm64 ;;
	*) die "$(msg "no release for this architecture ($(uname -m)); only amd64 and arm64 are built." \
		"このアーキテクチャ（$(uname -m)）向けのリリースはありません。amd64 と arm64 のみです。")" ;;
	esac

	local cmd
	for cmd in curl tar gzip install mktemp; do
		command -v "$cmd" >/dev/null 2>&1 || die "$(msg "$cmd is required." "$cmd が必要です。")"
	done
	local sha256
	if command -v sha256sum >/dev/null 2>&1; then
		sha256="sha256sum"
	elif command -v shasum >/dev/null 2>&1; then
		sha256="shasum -a 256"
	else
		die "$(msg 'sha256sum is required.' 'sha256sum が必要です。')"
	fi

	# Commands that change the system run as root, through sudo if needed.
	local sudo=()
	if [[ $(id -u) -ne 0 ]]; then
		command -v sudo >/dev/null 2>&1 ||
			die "$(msg 'run this as root, or install sudo.' 'root で実行するか、sudo をインストールしてください。')"
		sudo=(sudo)
	fi
	as_root() { "${sudo[@]}" "$@"; }

	local has_systemd=false
	if command -v systemctl >/dev/null 2>&1 && [[ -d /run/systemd/system ]]; then
		has_systemd=true
	fi

	# --- What is installed ---------------------------------------------------

	local installed=""
	if [[ -x $bin ]]; then
		installed=$("$bin" version 2>/dev/null | awk '{print $2}') || true
		[[ -n $installed ]] || installed="?"
	fi
	local service_installed=false
	[[ -f $unit_dir/homefs.service ]] && service_installed=true

	# --- The release ---------------------------------------------------------

	local version="${HOMEFS_VERSION:-}"
	if [[ -z $version && $release_version != __* ]]; then
		version="$release_version"
	fi
	if [[ -z $version ]]; then
		# Outside a release: releases/latest redirects to .../tag/<version>.
		local url
		url=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$repo/releases/latest") ||
			die "$(msg 'could not look up the latest release.' '最新のリリースを確認できませんでした。')"
		version="${url##*/}"
	fi
	local release_re='^v[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.+-]+)?$'
	[[ $version =~ $release_re ]] ||
		die "$(msg "invalid version: $version" "不正なバージョンです: $version")"

	# older A B succeeds if release A comes before release B (semver order:
	# a prerelease comes before its release, build metadata is ignored).
	older() {
		local a=${1#v} b=${2#v}
		a=${a%%+*} b=${b%%+*}
		[[ $a != "$b" ]] || return 1
		local ca=${a%%-*} cb=${b%%-*}
		if [[ $ca != "$cb" ]]; then
			[[ $(printf '%s\n%s\n' "$ca" "$cb" | sort -V | head -n 1) == "$ca" ]]
			return
		fi
		[[ $a != "$ca" ]] || return 1
		[[ $b != "$cb" ]] || return 0
		[[ $(printf '%s\n%s\n' "$a" "$b" | sort -V | head -n 1) == "$a" ]]
	}

	local base="https://github.com/$repo/releases/download/$version"
	local tmp
	tmp=$(mktemp -d)
	# shellcheck disable=SC2064 # expand tmp now
	trap "rm -rf -- '$tmp'" EXIT

	fetch() {
		curl -fsSL --proto '=https' --tlsv1.2 --retry 3 -o "$tmp/$1" "$base/$1" ||
			die "$(msg "could not download $base/$1" "ダウンロードできませんでした: $base/$1")"
	}

	# verify NAME checks a downloaded file against checksums.txt.
	verify() {
		local want got
		want=$(awk -v n="$1" '$2 == n || $2 == "*" n {print $1; exit}' "$tmp/checksums.txt")
		[[ -n $want ]] || die "$(msg "checksums.txt has no checksum for $1" "checksums.txt に $1 のチェックサムがありません")"
		got=$(cd "$tmp" && $sha256 "$1" | awk '{print $1}')
		[[ $got == "$want" ]] || die "$(msg "checksum mismatch for $1" "$1 のチェックサムが一致しません")"
	}

	local checksums_fetched=false
	fetch_checksums() {
		[[ $checksums_fetched == true ]] && return
		fetch checksums.txt
		checksums_fetched=true
	}

	local archive_name="homefs_${version}_linux_${arch}"

	# download_binary downloads the release archive, checks it and unpacks
	# the binary. Nothing on the system changes.
	download_binary() {
		step "$(msg "Downloading HomeFS $version ($arch)" "HomeFS $version（$arch）をダウンロードしています")"
		fetch_checksums
		fetch "$archive_name.tar.gz"
		verify "$archive_name.tar.gz"
		tar -xzf "$tmp/$archive_name.tar.gz" -C "$tmp" -- "$archive_name" ||
			die "$(msg "the archive does not contain $archive_name" "アーカイブに $archive_name がありません")"
	}

	# install_binary installs the binary unpacked by download_binary.
	install_binary() {
		# Install next to the old binary and check the version there (the
		# temporary directory may be mounted noexec), then rename it into
		# place, so a running HomeFS keeps its file and nobody sees a
		# half-written one.
		as_root install -d -m 0755 "$(dirname "$bin")"
		as_root install -m 0755 -o root -g root "$tmp/$archive_name" "$bin.new"
		local reported
		reported=$("$bin.new" version 2>/dev/null | awk '{print $2}') || true
		if [[ $reported != "$version" ]]; then
			as_root rm -f -- "$bin.new"
			die "$(msg "the downloaded binary reports version \"$reported\", not $version" \
				"ダウンロードしたバイナリのバージョンが $version ではなく \"$reported\" です")"
		fi
		as_root mv -f "$bin.new" "$bin"
		ok "$(msg "Installed $bin ($version)" "$bin をインストールしました（$version）")"
	}

	# download_units WITH_UPDATE downloads and checks the systemd units.
	download_units() {
		local with_update=$1 unit
		fetch_checksums
		grep -q ' homefs.service$' "$tmp/checksums.txt" ||
			die "$(msg "release $version has no systemd units; use a newer release for the service setup." \
				"リリース $version には systemd ユニットがありません。サービスとしてのセットアップには新しいリリースを使ってください。")"
		for unit in "${units[@]}"; do
			[[ $with_update == true || $unit == homefs.service ]] || continue
			fetch "$unit"
			verify "$unit"
		done
		if [[ $with_update != true ]]; then
			# Without the update units, "Update now" must not leave a
			# request that nothing installs (see README.md).
			sed -i 's|^Environment=HOMEFS_UPDATE_REQUEST=.*$|Environment=HOMEFS_UPDATE_REQUEST=|' "$tmp/homefs.service"
		fi
	}

	# install_units WITH_UPDATE installs the units fetched by download_units.
	install_units() {
		local with_update=$1 unit
		for unit in "${units[@]}"; do
			[[ -f $tmp/$unit ]] || continue
			as_root install -m 0644 -o root -g root "$tmp/$unit" "$unit_dir/$unit"
		done
		if [[ $with_update != true ]]; then
			# Remove the update units of an earlier installation.
			as_root systemctl disable --now homefs-update.path >/dev/null 2>&1 || true
			as_root rm -f -- "$unit_dir/homefs-update.path" "$unit_dir/homefs-update.service"
		fi
		as_root systemctl daemon-reload
		ok "$(msg "Installed the systemd units in $unit_dir" "systemd ユニットを $unit_dir に入れました")"
	}

	# url_hint prints the address of the web UI for port PORT.
	url_hint() {
		local host
		host=$(hostname -f 2>/dev/null || hostname 2>/dev/null || echo localhost)
		printf 'http://%s:%s' "$host" "$1"
	}

	# --- Actions -------------------------------------------------------------

	do_service() {
		id homefs >/dev/null 2>&1 || command -v useradd >/dev/null 2>&1 ||
			die "$(msg 'useradd is required.' 'useradd が必要です。')"
		local admin="" port="" with_update=true have_config=false
		if as_root test -e "$config"; then
			have_config=true
			info "$(msg "$config exists and is kept." "$config はすでにあるので、そのまま使います。")"
		else
			while true; do
				admin=$(ask "$(msg 'Name of the first (admin) user:' '最初のユーザー（管理者）の名前:')" admin) || exit 1
				[[ $admin =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ && ${#admin} -le 64 ]] && break
				warn "$(msg 'Use letters, digits, ".", "_" and "-", starting with a letter or digit.' \
					'英数字と「.」「_」「-」を使い、英数字で始めてください。')"
			done
			while true; do
				port=$(ask "$(msg 'Port of the web UI:' 'Web UI のポート番号:')" 8080) || exit 1
				[[ $port =~ ^[0-9]+$ ]] && ((port >= 1024 && port <= 65535)) && break
				warn "$(msg 'Choose a port from 1024 to 65535.' '1024〜65535 のポートを選んでください。')"
			done
		fi
		confirm "$(msg 'Allow admins to update HomeFS from the web UI?' '管理者が Web UI から HomeFS を更新できるようにしますか？')" y ||
			with_update=false

		echo
		info "$bold$(msg 'This will:' '次の作業を行います:')$reset"
		info "  - $(msg "install HomeFS $version to $bin" "HomeFS $version を $bin にインストール")"
		id homefs >/dev/null 2>&1 ||
			info "  - $(msg 'create the system user "homefs"' 'システムユーザー「homefs」を作成')"
		if [[ $have_config == false ]]; then
			info "  - $(msg "create $config with the user \"$admin\" (you are asked for a password)" \
				"$config を作成し、ユーザー「$admin」を登録（パスワードを入力します）")"
		fi
		info "  - $(msg "install homefs.service$([[ $with_update == true ]] && echo ', homefs-update.service and homefs-update.path') in $unit_dir" \
			"homefs.service$([[ $with_update == true ]] && echo '、homefs-update.service、homefs-update.path') を $unit_dir に配置")"
		info "  - $(msg 'enable and start them' '有効化して起動')"
		confirm "$(msg 'Continue?' '続けますか？')" y || exit 0
		echo

		# Download and check everything before changing the system.
		download_binary
		download_units "$with_update"
		install_binary

		if ! id homefs >/dev/null 2>&1; then
			local nologin=/usr/sbin/nologin
			[[ -x $nologin ]] || nologin=/sbin/nologin
			[[ -x $nologin ]] || nologin=/bin/false
			as_root useradd --system --user-group --home-dir "$data_dir" --no-create-home --shell "$nologin" homefs
			ok "$(msg 'Created the system user "homefs"' 'システムユーザー「homefs」を作成しました')"
		fi

		as_root install -d -o root -g homefs -m 0750 "$config_dir"
		# The users file that init writes into the data directory must
		# belong to the service user, like the directory itself.
		as_root install -d -o homefs -g homefs -m 0750 "$data_dir"
		if [[ $have_config == false ]]; then
			step "$(msg "Creating $config" "$config を作成しています")"
			# init asks for the password on the terminal, twice. Its next
			# steps on standard output are for running HomeFS by hand.
			local tries=0
			until as_root "$bin" init -config "$config" -data "$data_dir" -user "$admin" </dev/tty >/dev/null; do
				tries=$((tries + 1))
				((tries < 3)) || die "$(msg 'no configuration was created; run the installer again.' \
					'設定ファイルを作成できませんでした。インストーラをもう一度実行してください。')"
				warn "$(msg 'Try again.' 'もう一度入力してください。')"
			done
			if [[ $port != 8080 ]]; then
				as_root sed -i "s|^listen = \":8080\"\$|listen = \":$port\"|" "$config"
			fi
			as_root chgrp homefs "$config"
			as_root chmod 0640 "$config"
			ok "$(msg "Created $config" "$config を作成しました")"
		fi

		install_units "$with_update"
		local enable=(homefs.service)
		[[ $with_update == true ]] && enable+=(homefs-update.path)
		as_root systemctl enable --now "${enable[@]}"
		as_root systemctl restart homefs.service

		sleep 2
		if as_root systemctl is-active --quiet homefs.service; then
			# shellcheck disable=SC2016 # awk program
			[[ -n $port ]] || port=$(as_root awk -F'"' '/^listen = /{sub(/.*:/, "", $2); print $2; exit}' "$config")
			echo
			ok "$(msg 'HomeFS is running.' 'HomeFS が起動しました。')"
			info "  $(msg 'Open' '開く:') $(url_hint "${port:-8080}")"
			info "  $(msg 'Log:' 'ログ:') journalctl -u homefs -f"
			info "  $(msg 'Add a user:' 'ユーザー追加:') sudo homefs user add -config $config <name> && sudo systemctl restart homefs"
			info "  $(msg 'Reset a password:' 'パスワードの再設定:') sudo homefs user passwd -config $config <name>"
		else
			warn "$(msg 'homefs.service did not start; see "journalctl -u homefs".' \
				'homefs.service が起動しませんでした。"journalctl -u homefs" を確認してください。')"
			exit 1
		fi
	}

	do_binary() {
		info "$bold$(msg 'This will:' '次の作業を行います:')$reset"
		info "  - $(msg "install HomeFS $version to $bin" "HomeFS $version を $bin にインストール")"
		confirm "$(msg 'Continue?' '続けますか？')" y || exit 0
		echo
		download_binary
		install_binary
		echo
		info "$(msg 'Next steps:' '次の手順:')"
		info "  homefs init   $(msg '# create ~/.config/homefs/config.toml with a first user' '# 最初のユーザーと ~/.config/homefs/config.toml を作成')"
		info "  homefs        $(msg '# start the server on http://localhost:8080' '# http://localhost:8080 でサーバーを起動')"
	}

	do_update() {
		if [[ $installed == "$version" ]]; then
			ok "$(msg "HomeFS $version is already installed." "HomeFS $version はインストール済みです。")"
			return
		fi
		if [[ -z $installed ]]; then
			confirm "$(msg "Install HomeFS $version to $bin?" "HomeFS $version を $bin にインストールしますか？")" y || exit 0
		elif [[ $installed =~ $release_re ]] && older "$version" "$installed"; then
			warn "$(msg "The installed $installed is newer than $version." "インストール済みの $installed は $version より新しいバージョンです。")"
			confirm "$(msg "Downgrade HomeFS to $version?" "HomeFS を $version にダウングレードしますか？")" n || exit 0
		else
			confirm "$(msg "Update HomeFS from $installed to $version?" "HomeFS を $installed から $version に更新しますか？")" y || exit 0
		fi
		echo
		download_binary
		install_binary
		if [[ $has_systemd == true ]] && as_root systemctl is-active --quiet homefs.service; then
			as_root systemctl restart homefs.service
			ok "$(msg 'Restarted homefs.service (everybody has to sign in again)' \
				'homefs.service を再起動しました（全員再ログインが必要です）')"
		else
			info "$(msg 'Restart HomeFS to use the new version.' '新しいバージョンを使うには HomeFS を再起動してください。')"
		fi
	}

	do_uninstall() {
		info "$bold$(msg 'This will:' '次の作業を行います:')$reset"
		if [[ $service_installed == true ]]; then
			info "  - $(msg 'stop and remove the HomeFS systemd units' 'HomeFS の systemd ユニットを停止して削除')"
		fi
		info "  - $(msg "remove $bin" "$bin を削除")"
		info "$(msg "Your files ($data_dir), the configuration ($config_dir) and the user \"homefs\" are kept." \
			"ファイル（$data_dir）、設定（$config_dir）、ユーザー「homefs」は残します。")"
		confirm "$(msg 'Continue?' '続けますか？')" n || exit 0
		echo
		if [[ $service_installed == true ]]; then
			as_root systemctl disable --now homefs-update.path homefs.service >/dev/null 2>&1 || true
			local unit
			for unit in "${units[@]}"; do
				as_root rm -f -- "$unit_dir/$unit"
			done
			as_root systemctl daemon-reload
			ok "$(msg 'Removed the systemd units' 'systemd ユニットを削除しました')"
		fi
		as_root rm -f -- "$bin"
		ok "$(msg "Removed $bin" "$bin を削除しました")"
		info "$(msg 'To remove everything else as well:' '残したものも消す場合:')"
		info "  sudo rm -rf $config_dir $data_dir && sudo userdel homefs"
	}

	# --- Menu ----------------------------------------------------------------

	echo
	info "${bold}HomeFS installer${reset} ($version, linux/$arch)"
	if [[ -n $installed ]]; then
		info "$(msg "Installed: $bin ($installed)" "インストール済み: $bin（$installed）")$([[ $service_installed == true ]] && msg ', systemd service' '、systemd サービス')"
	fi
	echo

	local choices=() labels=()
	if [[ $service_installed != true ]]; then
		if [[ $has_systemd == true ]]; then
			choices+=(service)
			labels+=("$(msg 'Set HomeFS up as a systemd service (recommended): starts at boot, runs as the user "homefs", data in /var/lib/homefs' \
				'systemd サービスとしてセットアップ（推奨）: 起動時に自動起動、専用ユーザー「homefs」で動作、データは /var/lib/homefs')")
		fi
		if [[ -z $installed ]]; then
			choices+=(binary)
			labels+=("$(msg "Install only the binary to $bin and set it up yourself" "$bin にバイナリだけインストール（設定は自分で行う）")")
		fi
	fi
	if [[ -n $installed || $service_installed == true ]]; then
		choices+=(update)
		if [[ -n $installed ]]; then
			labels+=("$(msg "Update to $version" "$version に更新")")
		else
			labels+=("$(msg "Install the missing $bin ($version)" "見つからない $bin を入れ直す（$version）")")
		fi
		choices+=(uninstall)
		labels+=("$(msg 'Uninstall' 'アンインストール')")
	fi
	if [[ $has_systemd != true && $service_installed != true ]]; then
		info "$dim$(msg 'systemd was not found, so the service setup is not offered.' 'systemd が見つからないため、サービスとしてのセットアップは選べません。')$reset"
	fi

	local i
	for i in "${!choices[@]}"; do
		info "  $bold$((i + 1)))$reset ${labels[$i]}"
	done
	info "  ${bold}q)$reset $(msg 'Quit' '終了')"
	echo

	local choice
	while true; do
		choice=$(ask "$(msg 'Choose:' '番号を選んでください:')" 1) || exit 1
		[[ $choice == [qQ] ]] && exit 0
		if [[ $choice =~ ^[0-9]+$ ]] && ((choice >= 1 && choice <= ${#choices[@]})); then
			break
		fi
	done
	echo

	case "${choices[$((choice - 1))]}" in
	service) do_service ;;
	binary) do_binary ;;
	update) do_update ;;
	uninstall) do_uninstall ;;
	esac
}

main "$@"
