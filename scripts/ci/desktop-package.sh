#!/bin/bash
# Builds the desktop packages for one platform.
#
#   scripts/ci/desktop-package.sh mac|win
#
#   CSC_LINK (+ CSC_KEY_PASSWORD)     sign with this certificate; without it the package is an explicitly unsigned
#                                     development build with a placeholder app ID.
#   PERSONA_DESKTOP_VERSION           the package version (a release passes its tag without the leading "v").
#   PERSONA_DESKTOP_REQUIRE_SIGNING=1 refuse to build unless a certificate and the real app ID are supplied, so a
#                                     release can never fall back to the unsigned build.
#   APPLE_API_KEY_P8                  the App Store Connect API key's text (macOS notarization). electron-builder wants
#                                     a file, so it is written to a private temporary file for the build only.
set -euo pipefail
source "$(dirname "$0")/common.sh"
target="${1:?usage: scripts/ci/desktop-package.sh mac|win}"
case "$target" in
  mac) platform=mac ;;
  win) platform=win ;;
  *) printf 'usage: scripts/ci/desktop-package.sh mac|win\n' >&2; exit 2 ;;
esac
args=(--"$platform" --publish never)
if [[ -n "${PERSONA_DESKTOP_VERSION:-}" ]]; then
  if [[ ! "$PERSONA_DESKTOP_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
    printf 'desktop-package: FAIL PERSONA_DESKTOP_VERSION is not a semantic version: %s\n' "$PERSONA_DESKTOP_VERSION" >&2
    exit 2
  fi
  args+=("-c.extraMetadata.version=$PERSONA_DESKTOP_VERSION")
  if [[ "$PERSONA_DESKTOP_VERSION" == *-beta.* ]]; then
    # electron-builder otherwise writes latest.yml even for a prerelease version. The beta updater channel and
    # immutable prerelease are a pair: a stable package's latest.yml is never named or replaced here.
    args+=("-c.publish.channel=beta" "-c.publish.releaseType=prerelease")
  elif [[ "$PERSONA_DESKTOP_VERSION" == *-* ]]; then
    printf 'desktop-package: FAIL only beta prereleases have a supported update channel: %s\n' "$PERSONA_DESKTOP_VERSION" >&2
    exit 2
  fi
fi
if [[ "${PERSONA_DESKTOP_REQUIRE_SIGNING:-}" == 1 ]]; then
  if [[ -z "${CSC_LINK:-}" ]]; then
    printf 'desktop-package: FAIL signing is required but no certificate was supplied\n' >&2
    exit 2
  fi
  if [[ -z "${PERSONA_DESKTOP_APP_ID:-}" || "$PERSONA_DESKTOP_APP_ID" == com.example.* ]]; then
    printf 'desktop-package: FAIL signing is required but PERSONA_DESKTOP_APP_ID is not the registered app ID\n' >&2
    exit 2
  fi
fi
# electron-builder does not expand ${env.*} macros in the top-level `appId`
# field: the literal placeholder is sanitized into CFBundleIdentifier
# `env.PERSONADESKTOPAPPID`. Pass the resolved id as a CLI config override,
# which wins over electron-builder.yml and is used directly. Only a real
# registered id is injected; unsigned/example lanes keep their yml id.
if [[ -n "${PERSONA_DESKTOP_APP_ID:-}" && "$PERSONA_DESKTOP_APP_ID" != com.example.* ]]; then
  args+=("-c.appId=$PERSONA_DESKTOP_APP_ID")
fi
if [[ -n "${CSC_LINK:-}" ]]; then
  if [[ -n "${APPLE_API_KEY_P8:-}" ]]; then
    key_directory="$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/persona-notary-XXXXXX")"
    trap 'rm -rf "${key_directory:?}"' EXIT
    (umask 077 && printf '%s\n' "$APPLE_API_KEY_P8" > "$key_directory/AuthKey.p8")
    export APPLE_API_KEY="$key_directory/AuthKey.p8"
    unset APPLE_API_KEY_P8
  fi
  ci_run 'Desktop signed package' 2400 npm --prefix desktop run dist -- "${args[@]}"
else
  printf 'desktop-package: no signing certificate supplied; producing an explicitly unsigned development package\n'
  ci_run 'Desktop unsigned package' 2400 npm --prefix desktop run dist:unsigned -- "${args[@]}"
fi
if [[ "$target" == mac ]]; then
  images=(desktop/release/Persona-*-mac-universal.dmg)
  if [[ ${#images[@]} -ne 1 || ! -f "${images[0]}" ]]; then
    printf 'desktop-package: FAIL expected exactly one universal macOS DMG\n' >&2
    exit 1
  fi
  artifact_check=(python3 scripts/release/check_macos_artifact.py
    desktop/release/mac-universal/Persona.app "${images[0]}")
  if [[ -n "${PERSONA_DESKTOP_APP_ID:-}" ]]; then
    artifact_check+=(--expected-bundle-id "$PERSONA_DESKTOP_APP_ID")
  fi
  ci_run 'Desktop macOS 15 universal artifact' 180 "${artifact_check[@]}"
fi
