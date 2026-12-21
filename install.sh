#!/usr/bin/env sh
# Dodo installer for macOS and Linux.
# Downloads a verified release binary, optionally configures PATH, and optionally installs Dodo Agent Skill.
#
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/Sunmedalia/dodo/main/install.sh | sh
#   curl -fsSL https://raw.githubusercontent.com/Sunmedalia/dodo/main/install.sh | sh -s -- --yes
#   curl -fsSL https://raw.githubusercontent.com/Sunmedalia/dodo/main/install.sh | sh -s -- --version v0.1.6
#
# Environment variables:
#   DODO_VERSION         Release version to install (default: latest)
#   DODO_INSTALL_DIR     Binary installation directory (default: $HOME/.local/bin)
#   DODO_REPO            GitHub repository (default: Sunmedalia/dodo)
#   DODO_GITHUB_URL      GitHub base URL or mirror (default: https://github.com)
#   DODO_MODIFY_PATH     Set to 1/0 to control shell profile PATH modification
#   DODO_NO_MODIFY_PATH  Set to 1 to skip updating shell profile PATH
#   DODO_INSTALL_SKILLS  Set to 1/0 to control Agent Skill installation
#   DODO_SKIP_SKILLS     Set to 1 to skip installing Agent Skill
#   DODO_SKILLS_DIRS     Colon-separated list of custom skill target directories
#   DODO_YES             Set to 1 to accept defaults without interactive prompts
#   DODO_INTERACTIVE     Set to 1 to force interactive prompts

set -eu

parse_bool() {
	case "$1" in
		1|true|TRUE|True|yes|YES|Yes|on|ON|On)
			printf '1'
			;;
		0|false|FALSE|False|no|NO|No|off|OFF|Off)
			printf '0'
			;;
		*)
			return 1
			;;
	esac
}

REPO="${DODO_REPO:-Sunmedalia/dodo}"
GITHUB_URL="${DODO_GITHUB_URL:-https://github.com}"
GITHUB_URL="${GITHUB_URL%/}"
VERSION="${DODO_VERSION:-latest}"
INSTALL_DIR="${DODO_INSTALL_DIR:-${HOME:-}/.local/bin}"

NO_MODIFY_PATH=0
PATH_EXPLICIT=0
if [ -n "${DODO_MODIFY_PATH+x}" ] && [ -n "${DODO_MODIFY_PATH}" ]; then
	if val=$(parse_bool "$DODO_MODIFY_PATH"); then
		if [ "$val" = "1" ]; then
			NO_MODIFY_PATH=0
		else
			NO_MODIFY_PATH=1
		fi
		PATH_EXPLICIT=1
	else
		printf 'error: invalid DODO_MODIFY_PATH value: %s (expected 0/1 or true/false)\n' "$DODO_MODIFY_PATH" >&2
		exit 1
	fi
fi
if [ -n "${DODO_NO_MODIFY_PATH+x}" ] && [ -n "${DODO_NO_MODIFY_PATH}" ]; then
	if val=$(parse_bool "$DODO_NO_MODIFY_PATH"); then
		NO_MODIFY_PATH="$val"
		PATH_EXPLICIT=1
	else
		printf 'error: invalid DODO_NO_MODIFY_PATH value: %s (expected 0/1 or true/false)\n' "$DODO_NO_MODIFY_PATH" >&2
		exit 1
	fi
fi

SKIP_SKILLS=0
SKILLS_EXPLICIT=0
if [ -n "${DODO_INSTALL_SKILLS+x}" ] && [ -n "${DODO_INSTALL_SKILLS}" ]; then
	if val=$(parse_bool "$DODO_INSTALL_SKILLS"); then
		if [ "$val" = "1" ]; then
			SKIP_SKILLS=0
		else
			SKIP_SKILLS=1
		fi
		SKILLS_EXPLICIT=1
	else
		printf 'error: invalid DODO_INSTALL_SKILLS value: %s (expected 0/1 or true/false)\n' "$DODO_INSTALL_SKILLS" >&2
		exit 1
	fi
fi
if [ -n "${DODO_SKIP_SKILLS+x}" ] && [ -n "${DODO_SKIP_SKILLS}" ]; then
	if val=$(parse_bool "$DODO_SKIP_SKILLS"); then
		SKIP_SKILLS="$val"
		SKILLS_EXPLICIT=1
	else
		printf 'error: invalid DODO_SKIP_SKILLS value: %s (expected 0/1 or true/false)\n' "$DODO_SKIP_SKILLS" >&2
		exit 1
	fi
fi

SKILLS_DIRS="${DODO_SKILLS_DIRS:-}"
if [ -n "$SKILLS_DIRS" ]; then
	SKILLS_EXPLICIT=1
fi

ASSUME_YES=0
if [ -n "${DODO_YES+x}" ] && [ -n "${DODO_YES}" ]; then
	if val=$(parse_bool "$DODO_YES"); then
		ASSUME_YES="$val"
	else
		printf 'error: invalid DODO_YES value: %s (expected 0/1 or true/false)\n' "$DODO_YES" >&2
		exit 1
	fi
fi

FORCE_INTERACTIVE=0
if [ -n "${DODO_INTERACTIVE+x}" ] && [ -n "${DODO_INTERACTIVE}" ]; then
	if val=$(parse_bool "$DODO_INTERACTIVE"); then
		FORCE_INTERACTIVE="$val"
	else
		printf 'error: invalid DODO_INTERACTIVE value: %s (expected 0/1 or true/false)\n' "$DODO_INTERACTIVE" >&2
		exit 1
	fi
fi

if [ -t 1 ] && [ -z "${NO_COLOR:-}" ]; then
	C_RESET='\033[0m'
	C_BOLD='\033[1m'
	C_GREEN='\033[32m'
	C_YELLOW='\033[33m'
	C_RED='\033[31m'
	C_CYAN='\033[36m'
else
	C_RESET=''
	C_BOLD=''
	C_GREEN=''
	C_YELLOW=''
	C_RED=''
	C_CYAN=''
fi

info() {
	printf '%b==>%b %s\n' "$C_CYAN" "$C_RESET" "$1"
}

ok() {
	printf '%b✓%b %s\n' "$C_GREEN" "$C_RESET" "$1"
}

warn() {
	printf '%bwarning:%b %s\n' "$C_YELLOW" "$C_RESET" "$1" >&2
}

die() {
	printf '%berror:%b %s\n' "$C_RED" "$C_RESET" "$1" >&2
	exit 1
}

usage() {
	cat <<'EOF'
Install Dodo binary, optionally configure PATH, and optionally install Dodo Agent Skill.

In an interactive terminal, the installer prompts before downloading to confirm
whether to modify shell PATH and whether to install the Dodo Agent Skill (unless
already specified via flags, environment variables, or --yes).

Usage:
  install.sh [options]

Options:
  -v, --version <ver>       Release version to install (e.g. v0.1.6, 0.1.6, latest)
  -b, --bin-dir <dir>       Directory to install the dodo binary (default: ~/.local/bin)
  --skills-dir <dir>        Target directory for Agent Skill (repeatable; overrides default)
  --install-skills          Install Dodo Agent Skill without prompting (alias: --with-skills)
  --skip-skills             Skip installing Dodo Agent Skill (alias: --no-skills)
  --modify-path             Add install dir to shell profile PATH without prompting
  --no-modify-path          Do not modify shell profile files to add PATH
  -y, --yes                 Non-interactive mode; accept defaults for unspecified options
  -i, --interactive         Prompt interactively for PATH and Skill options
  -h, --help                Show this help message

Environment variables:
  DODO_VERSION              Same as --version
  DODO_INSTALL_DIR          Same as --bin-dir
  DODO_REPO                 GitHub repo (default: Sunmedalia/dodo)
  DODO_GITHUB_URL           GitHub base URL or mirror (default: https://github.com)
  DODO_MODIFY_PATH=1|0      Same as --modify-path / --no-modify-path
  DODO_NO_MODIFY_PATH=1     Same as --no-modify-path
  DODO_INSTALL_SKILLS=1|0   Same as --install-skills / --skip-skills
  DODO_SKIP_SKILLS=1        Same as --skip-skills
  DODO_SKILLS_DIRS          Colon-separated skill install directories
  DODO_YES=1                Same as --yes
  DODO_INTERACTIVE=1        Same as --interactive
EOF
}

CLI_SKILLS_DIRS=""

while [ $# -gt 0 ]; do
	case "$1" in
		-v|--version)
			[ $# -ge 2 ] || die "$1 requires a value"
			VERSION="$2"
			shift 2
			;;
		--version=*)
			VERSION="${1#*=}"
			shift
			;;
		-b|--bin-dir)
			[ $# -ge 2 ] || die "$1 requires a value"
			INSTALL_DIR="$2"
			shift 2
			;;
		--bin-dir=*)
			INSTALL_DIR="${1#*=}"
			shift
			;;
		--skills-dir)
			[ $# -ge 2 ] || die "$1 requires a value"
			if [ -n "$CLI_SKILLS_DIRS" ]; then
				CLI_SKILLS_DIRS="${CLI_SKILLS_DIRS}:$2"
			else
				CLI_SKILLS_DIRS="$2"
			fi
			SKILLS_EXPLICIT=1
			shift 2
			;;
		--skills-dir=*)
			val="${1#*=}"
			if [ -n "$CLI_SKILLS_DIRS" ]; then
				CLI_SKILLS_DIRS="${CLI_SKILLS_DIRS}:${val}"
			else
				CLI_SKILLS_DIRS="$val"
			fi
			SKILLS_EXPLICIT=1
			shift
			;;
		--install-skills|--with-skills)
			SKIP_SKILLS=0
			SKILLS_EXPLICIT=1
			shift
			;;
		--skip-skills|--no-skills)
			SKIP_SKILLS=1
			SKILLS_EXPLICIT=1
			shift
			;;
		--modify-path)
			NO_MODIFY_PATH=0
			PATH_EXPLICIT=1
			shift
			;;
		--no-modify-path)
			NO_MODIFY_PATH=1
			PATH_EXPLICIT=1
			shift
			;;
		-y|--yes|--non-interactive)
			ASSUME_YES=1
			FORCE_INTERACTIVE=0
			shift
			;;
		-i|--interactive)
			FORCE_INTERACTIVE=1
			ASSUME_YES=0
			shift
			;;
		-h|--help)
			usage
			exit 0
			;;
		*)
			die "unknown option: $1 (run with --help for usage)"
			;;
	esac
done

if [ -n "$CLI_SKILLS_DIRS" ]; then
	SKILLS_DIRS="$CLI_SKILLS_DIRS"
fi

[ -n "${HOME:-}" ] || die "HOME environment variable is not set"
[ -n "$INSTALL_DIR" ] || die "install directory cannot be empty"

# Strip trailing slash from INSTALL_DIR unless it is "/"
if [ "$INSTALL_DIR" != "/" ]; then
	INSTALL_DIR="${INSTALL_DIR%/}"
fi

case "$INSTALL_DIR" in
	*"
"*|*'"'*)
		die "DODO_INSTALL_DIR contains unsupported characters"
		;;
esac

command -v tar >/dev/null 2>&1 || die "tar is required to install dodo"

DOWNLOADER=""
if command -v curl >/dev/null 2>&1; then
	DOWNLOADER="curl"
elif command -v wget >/dev/null 2>&1; then
	DOWNLOADER="wget"
else
	die "curl or wget is required to download dodo"
fi

http_download() {
	url="$1"
	dest="$2"
	if [ "$DOWNLOADER" = "curl" ]; then
		curl -fsSL --retry 3 --retry-delay 1 -o "$dest" "$url"
	else
		wget -qO "$dest" "$url"
	fi
}

detect_platform() {
	raw_os=$(uname -s)
	case "$raw_os" in
		Darwin) OS="darwin" ;;
		Linux)  OS="linux" ;;
		MINGW*|MSYS*|CYGWIN*)
			die "Windows detected ($raw_os). Please download dodo_<version>_windows_amd64.zip from ${GITHUB_URL}/${REPO}/releases/latest"
			;;
		*)
			die "unsupported operating system: $raw_os"
			;;
	esac

	raw_arch=$(uname -m)
	case "$raw_arch" in
		x86_64|amd64)  ARCH="amd64" ;;
		arm64|aarch64) ARCH="arm64" ;;
		*)
			die "unsupported CPU architecture: $raw_arch (supported: amd64, arm64)"
			;;
	esac
}

resolve_tag() {
	if [ -n "$VERSION" ] && [ "$VERSION" != "latest" ]; then
		case "$VERSION" in
			v*) TAG="$VERSION" ;;
			*)  TAG="v${VERSION}" ;;
		esac
		return 0
	fi

	latest_url="${GITHUB_URL}/${REPO}/releases/latest"
	resolved_tag=""

	if [ "$DOWNLOADER" = "curl" ]; then
		eff_url=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "$latest_url" 2>/dev/null || true)
		case "$eff_url" in
			*/releases/tag/*)
				resolved_tag="${eff_url##*/releases/tag/}"
				resolved_tag="${resolved_tag%%[?#]*}"
				;;
		esac
	else
		eff_url=$(wget --spider -S --max-redirect=5 "$latest_url" 2>&1 | awk '/^[[:space:]]*[Ll]ocation:/ {loc=$2} END {gsub(/\r/, "", loc); print loc}')
		case "$eff_url" in
			*/releases/tag/*)
				resolved_tag="${eff_url##*/releases/tag/}"
				resolved_tag="${resolved_tag%%[?#]*}"
				;;
		esac
	fi

	if [ -z "$resolved_tag" ] && [ "$GITHUB_URL" = "https://github.com" ]; then
		api_json="${TMP_DIR}/latest.json"
		if http_download "https://api.github.com/repos/${REPO}/releases/latest" "$api_json" 2>/dev/null; then
			resolved_tag=$(sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$api_json" | head -n 1)
		fi
	fi

	[ -n "$resolved_tag" ] || die "failed to determine latest release tag from ${latest_url} (specify --version vX.Y.Z)"
	TAG="$resolved_tag"
}

sha256_file() {
	target="$1"
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$target" | awk '{print $1}'
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$target" | awk '{print $1}'
	elif command -v openssl >/dev/null 2>&1; then
		openssl dgst -sha256 "$target" | awk '{print $NF}'
	else
		return 1
	fi
}

verify_checksum() {
	archive_file="$1"
	archive_name="$2"
	sums_file="$3"

	expected=$(awk -v name="$archive_name" '
		$2 == name || $2 == "*" name { print $1; exit }
	' "$sums_file" | tr '[:upper:]' '[:lower:]')
	[ -n "$expected" ] || die "checksum entry for ${archive_name} not found in SHA256SUMS"

	actual=$(sha256_file "$archive_file" | tr '[:upper:]' '[:lower:]') || die "no SHA-256 tool found (need sha256sum, shasum, or openssl)"
	if [ "$actual" != "$expected" ]; then
		die "SHA-256 mismatch for ${archive_name} (expected ${expected}, got ${actual})"
	fi
}

format_export_path() {
	dir="$1"
	case "$dir" in
		"$HOME")
			printf '%s' '$HOME'
			;;
		"$HOME"/*)
			printf '$HOME%s' "${dir#"$HOME"}"
			;;
		*)
			printf '%s' "$dir"
			;;
	esac
}

format_display_path() {
	dir="$1"
	case "$dir" in
		"$HOME")
			printf '%s' '~'
			;;
		"$HOME"/*)
			printf '~%s' "${dir#"$HOME"}"
			;;
		*)
			printf '%s' "$dir"
			;;
	esac
}

is_in_path() {
	case ":${PATH:-}:" in
		*":${1}:"*|*":${1}/:"*) return 0 ;;
		*) return 1 ;;
	esac
}

describe_path_targets() {
	shell_name=$(basename "${SHELL:-sh}")
	case "$shell_name" in
		zsh)
			format_display_path "${ZDOTDIR:-$HOME}/.zshrc"
			;;
		bash)
			if [ "$OS" = "darwin" ] || [ -f "${HOME}/.bash_profile" ]; then
				printf '%s, %s' "$(format_display_path "${HOME}/.bashrc")" "$(format_display_path "${HOME}/.bash_profile")"
			else
				format_display_path "${HOME}/.bashrc"
			fi
			;;
		fish)
			format_display_path "${XDG_CONFIG_HOME:-$HOME/.config}/fish/conf.d/dodo.fish"
			;;
		*)
			format_display_path "${HOME}/.profile"
			;;
	esac
}

resolve_skills_target_dirs() {
	if [ -n "$SKILLS_DIRS" ]; then
		printf '%s' "$SKILLS_DIRS"
		return 0
	fi
	dirs="${HOME}/.agents/skills"
	if [ -d "${HOME}/.claude" ] || command -v claude >/dev/null 2>&1; then
		dirs="${dirs}:${HOME}/.claude/skills"
	fi
	printf '%s' "$dirs"
}

describe_skills_targets() {
	raw_dirs=$(resolve_skills_target_dirs)
	out=""
	rem="${raw_dirs}:"
	while [ -n "$rem" ]; do
		d="${rem%%:*}"
		rem="${rem#*:}"
		[ -n "$d" ] || continue
		disp=$(format_display_path "$d")
		if [ -n "$out" ]; then
			out="${out}, ${disp}"
		else
			out="$disp"
		fi
	done
	printf '%s' "$out"
}

PROMPT_INPUT=""

detect_prompt_input() {
	PROMPT_INPUT=""
	if [ "$ASSUME_YES" = "1" ]; then
		return 0
	fi
	if [ "$FORCE_INTERACTIVE" = "1" ]; then
		if [ -t 0 ] || [ ! -t 1 ]; then
			PROMPT_INPUT="stdin"
		elif ( : </dev/tty ) 2>/dev/null; then
			PROMPT_INPUT="/dev/tty"
		else
			PROMPT_INPUT="stdin"
		fi
		return 0
	fi
	case "${CI:-}" in
		1|true|TRUE|yes|YES)
			return 0
			;;
	esac
	if [ -t 0 ] && [ -t 1 ]; then
		PROMPT_INPUT="stdin"
	elif [ -t 1 ] && ( : </dev/tty ) 2>/dev/null; then
		PROMPT_INPUT="/dev/tty"
	fi
}

prompt_yes_no() {
	question="$1"
	default_ans="${2:-y}"
	if [ "$default_ans" = "y" ]; then
		suffix="[Y/n]"
	else
		suffix="[y/N]"
	fi
	while :; do
		printf '%b?%b %s %s: ' "$C_CYAN" "$C_RESET" "$question" "$suffix"
		if [ "$PROMPT_INPUT" = "/dev/tty" ]; then
			if ! IFS= read -r ans </dev/tty; then
				die "interactive input ended before an answer was received"
			fi
		else
			if ! IFS= read -r ans; then
				die "interactive input ended before an answer was received"
			fi
		fi
		ans=$(printf '%s' "$ans" | tr '[:upper:]' '[:lower:]' | tr -d ' \t\r')
		case "$ans" in
			"")
				if [ "$default_ans" = "y" ]; then
					return 0
				fi
				return 1
				;;
			y|yes)
				return 0
				;;
			n|no)
				return 1
				;;
			*)
				printf 'Please answer y or n.\n'
				;;
		esac
	done
}

prompt_install_options() {
	detect_prompt_input
	[ -n "$PROMPT_INPUT" ] || return 0

	ask_path=0
	if [ "$PATH_EXPLICIT" != "1" ] && ! is_in_path "$INSTALL_DIR"; then
		ask_path=1
	fi
	ask_skills=0
	if [ "$SKILLS_EXPLICIT" != "1" ]; then
		ask_skills=1
	fi

	if [ "$ask_path" = "0" ] && [ "$ask_skills" = "0" ]; then
		return 0
	fi

	info "Install options for Dodo ${TAG} (${OS}/${ARCH}) -> $(format_display_path "${INSTALL_DIR}/dodo")"

	if [ "$ask_path" = "1" ]; then
		profile_hint=$(describe_path_targets)
		if prompt_yes_no "Modify shell profile (${profile_hint}) to add $(format_display_path "$INSTALL_DIR") to PATH?" "y"; then
			NO_MODIFY_PATH=0
		else
			NO_MODIFY_PATH=1
		fi
	fi

	if [ "$ask_skills" = "1" ]; then
		skills_hint=$(describe_skills_targets)
		if prompt_yes_no "Install Dodo Agent Skills from ${TAG} to ${skills_hint}?" "y"; then
			SKIP_SKILLS=0
		else
			SKIP_SKILLS=1
		fi
	fi
}

UPDATED_PROFILES=""
TARGET_PROFILE=""
ALREADY_IN_PATH=0

record_profile() {
	profile="$1"
	if [ -n "$UPDATED_PROFILES" ]; then
		UPDATED_PROFILES="${UPDATED_PROFILES}
${profile}"
	else
		UPDATED_PROFILES="$profile"
	fi
}

append_posix_path() {
	rc_file="$1"
	export_path="$2"
	literal_dir="$3"

	if [ -z "$TARGET_PROFILE" ]; then
		TARGET_PROFILE="$rc_file"
	fi

	rc_dir=$(dirname "$rc_file")
	mkdir -p "$rc_dir"

	if [ -f "$rc_file" ]; then
		if grep -Fq "$literal_dir" "$rc_file" 2>/dev/null || grep -Fq "$export_path" "$rc_file" 2>/dev/null; then
			return 0
		fi
	fi

	{
		printf '\n# Added by dodo installer\n'
		printf 'export PATH="%s:$PATH"\n' "$export_path"
	} >> "$rc_file"
	record_profile "$rc_file"
}

configure_fish_path() {
	fish_conf="${XDG_CONFIG_HOME:-$HOME/.config}/fish/conf.d/dodo.fish"
	export_path="$1"
	literal_dir="$2"

	if [ -z "$TARGET_PROFILE" ]; then
		TARGET_PROFILE="$fish_conf"
	fi

	mkdir -p "$(dirname "$fish_conf")"
	if [ -f "$fish_conf" ]; then
		if grep -Fq "$literal_dir" "$fish_conf" 2>/dev/null || grep -Fq "$export_path" "$fish_conf" 2>/dev/null; then
			return 0
		fi
	fi

	{
		printf '# Added by dodo installer\n'
		printf 'fish_add_path "%s"\n' "$export_path"
	} > "$fish_conf"
	record_profile "$fish_conf"
}

configure_path() {
	if is_in_path "$INSTALL_DIR"; then
		ALREADY_IN_PATH=1
		ok "PATH already includes ${INSTALL_DIR}"
		return 0
	fi

	if [ "$NO_MODIFY_PATH" = "1" ]; then
		warn "Skipping PATH modification. Add ${INSTALL_DIR} to your PATH manually."
		return 0
	fi

	export_path=$(format_export_path "$INSTALL_DIR")
	shell_name=$(basename "${SHELL:-sh}")

	case "$shell_name" in
		zsh)
			append_posix_path "${ZDOTDIR:-$HOME}/.zshrc" "$export_path" "$INSTALL_DIR"
			;;
		bash)
			append_posix_path "${HOME}/.bashrc" "$export_path" "$INSTALL_DIR"
			if [ "$OS" = "darwin" ] || [ -f "${HOME}/.bash_profile" ]; then
				append_posix_path "${HOME}/.bash_profile" "$export_path" "$INSTALL_DIR"
			fi
			;;
		fish)
			configure_fish_path "$export_path" "$INSTALL_DIR"
			;;
		*)
			append_posix_path "${HOME}/.profile" "$export_path" "$INSTALL_DIR"
			;;
	esac

	if [ -n "$UPDATED_PROFILES" ]; then
		printf '%s\n' "$UPDATED_PROFILES" | while IFS= read -r prof; do
			[ -n "$prof" ] && ok "Added ${INSTALL_DIR} to PATH in ${prof}"
		done
	else
		ok "PATH entry already present in shell profile"
	fi
}

# Keep local edits recoverable outside the active skill names.
backup_skill() {
	if [ -z "$backup_dir" ]; then
		backup_dir=$(mktemp -d "${target_dir}/.dodo-backup.XXXXXX")
		info "Backing up existing skills to ${backup_dir}"
	fi
	mv "$1" "$backup_dir/"
}

install_skills() {
	if [ "$SKIP_SKILLS" = "1" ]; then
		info "Skipping Agent Skill installation"
		return 0
	fi

	src_tar="${TMP_DIR}/source.tar.gz"
	src_url="${GITHUB_URL}/${REPO}/archive/refs/tags/${TAG}.tar.gz"
	info "Downloading Dodo Agent Skill (${TAG})..."
	http_download "$src_url" "$src_tar" || die "failed to download skills archive from ${src_url}"

	src_dir="${TMP_DIR}/src"
	mkdir -p "$src_dir"
	tar -xzf "$src_tar" -C "$src_dir"

	src_root=$(find "$src_dir" -mindepth 1 -maxdepth 1 -type d | head -n 1)
	skills_src="${src_root}/.agents/skills"
	if [ -z "$src_root" ] || [ ! -d "$skills_src" ]; then
		warn "No .agents/skills directory found in ${TAG}; skipping skills installation."
		return 0
	fi

	target_dirs=$(resolve_skills_target_dirs)

	installed_names=""
	for skill_dir in "${skills_src}"/*; do
		[ -d "$skill_dir" ] || continue
		[ -f "${skill_dir}/SKILL.md" ] || continue
		skill_name=$(basename "$skill_dir")
		if [ -n "$installed_names" ]; then
			installed_names="${installed_names}, ${skill_name}"
		else
			installed_names="$skill_name"
		fi
	done

	if [ -z "$installed_names" ]; then
		warn "No valid skills found in ${skills_src}; skipping."
		return 0
	fi

	remaining="${target_dirs}:"
	while [ -n "$remaining" ]; do
		target_dir="${remaining%%:*}"
		remaining="${remaining#*:}"
		[ -n "$target_dir" ] || continue
		mkdir -p "$target_dir"
		backup_dir=""
		for skill_dir in "${skills_src}"/*; do
			[ -d "$skill_dir" ] || continue
			[ -f "${skill_dir}/SKILL.md" ] || continue
			skill_name=$(basename "$skill_dir")
			dest_skill="${target_dir}/${skill_name}"
			if [ -d "$dest_skill" ] && [ ! -L "$dest_skill" ] && diff -qr "$skill_dir" "$dest_skill" >/dev/null 2>&1; then
				continue
			fi
			stage=$(mktemp -d "${target_dir}/.dodo-install.XXXXXX")
			cp -R "$skill_dir" "$stage/"
			if [ -e "$dest_skill" ] || [ -L "$dest_skill" ]; then
				backup_skill "$dest_skill"
			fi
			mv "$stage/$skill_name" "$dest_skill"
			rmdir "$stage"
		done
		# Clean up legacy split skills when installing the consolidated dodo skill.
		if [ -f "${skills_src}/dodo/SKILL.md" ]; then
			for legacy_skill in dodo-hooks dodo-inbox dodo-mux dodo-orchestration; do
				if [ ! -e "${skills_src}/${legacy_skill}" ] && [ -f "${target_dir}/${legacy_skill}/SKILL.md" ]; then
					backup_skill "${target_dir}/${legacy_skill}"
				fi
			done
		fi
		ok "Installed skills (${installed_names}) to ${target_dir}"
	done
}

TMP_DIR=$(mktemp -d "${TMPDIR:-/tmp}/dodo-install.XXXXXX")
trap 'rm -rf "$TMP_DIR"' EXIT INT TERM HUP

detect_platform
resolve_tag

case "$TAG" in
	*/*|*..*|*" "*)
		die "invalid release tag: ${TAG}"
		;;
esac
VER="${TAG#v}"

# Parse the entire install block before a prompt can read from stdin (curl | sh).
{
prompt_install_options

ARCHIVE="dodo_${VER}_${OS}_${ARCH}.tar.gz"
BASE_RELEASE_URL="${GITHUB_URL}/${REPO}/releases/download/${TAG}"

info "Installing Dodo ${TAG} (${OS}/${ARCH})..."
http_download "${BASE_RELEASE_URL}/${ARCHIVE}" "${TMP_DIR}/${ARCHIVE}" || die "failed to download ${BASE_RELEASE_URL}/${ARCHIVE}"
http_download "${BASE_RELEASE_URL}/SHA256SUMS" "${TMP_DIR}/SHA256SUMS" || die "failed to download ${BASE_RELEASE_URL}/SHA256SUMS"

info "Verifying SHA-256 checksum..."
verify_checksum "${TMP_DIR}/${ARCHIVE}" "$ARCHIVE" "${TMP_DIR}/SHA256SUMS"
ok "Checksum verified"

mkdir -p "${TMP_DIR}/bin"
tar -xzf "${TMP_DIR}/${ARCHIVE}" -C "${TMP_DIR}/bin"
[ -f "${TMP_DIR}/bin/dodo" ] || die "extracted archive did not contain a dodo binary"

mkdir -p "$INSTALL_DIR"
tmp_bin="${INSTALL_DIR}/.dodo.tmp.$$"
cp "${TMP_DIR}/bin/dodo" "$tmp_bin"
chmod 0755 "$tmp_bin"
mv -f "$tmp_bin" "${INSTALL_DIR}/dodo"
ok "Installed binary to ${INSTALL_DIR}/dodo"

configure_path
install_skills

installed_ver=$("${INSTALL_DIR}/dodo" --version 2>/dev/null || printf 'dodo %s' "$TAG")
printf '\n%bDodo installed successfully!%b (%s)\n' "$C_BOLD" "$C_RESET" "$installed_ver"

if [ "$ALREADY_IN_PATH" -ne 1 ]; then
	if [ -n "$TARGET_PROFILE" ]; then
		printf 'Reload your shell or run:\n'
		printf '  source "%s"\n' "$TARGET_PROFILE"
	else
		printf 'Add dodo to your PATH:\n'
		printf '  export PATH="%s:$PATH"\n' "$(format_export_path "$INSTALL_DIR")"
	fi
fi

printf 'Get started:\n'
printf '  dodo .                         # launch workbench in current directory\n'
printf '  dodo hook install <agent>      # bridge Claude / Codex / Gemini / AGY / Pi / OpenCode\n'
}
