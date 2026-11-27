#!/bin/sh
# Signs the downloads in dist/ when signing certificates are configured as
# GitHub secrets; without them it does nothing. Run by the release workflow
# after packaging/build-release.sh.
#
# Windows (Authenticode, via osslsigncode):
#   WINDOWS_CERT_PFX       base64 of the code-signing certificate (.pfx)
#   WINDOWS_CERT_PASSWORD  its password
# macOS (Developer ID + notarization, via rcodesign):
#   MACOS_CERT_P12         base64 of the "Developer ID Application" certificate (.p12)
#   MACOS_CERT_PASSWORD    its password
#   MACOS_NOTARY_KEY_JSON  App Store Connect API key, as made by `rcodesign encode-app-store-connect-api-key`
set -e
cd "$(dirname "$0")/.."
signed=0

if [ -n "$WINDOWS_CERT_PFX" ]; then
  command -v osslsigncode >/dev/null || sudo apt-get install -y osslsigncode >/dev/null
  echo "$WINDOWS_CERT_PFX" | base64 -d > /tmp/win.pfx
  for f in dist/*.exe; do
    osslsigncode sign -pkcs12 /tmp/win.pfx -pass "$WINDOWS_CERT_PASSWORD" -h sha256 \
      -n "Drive Atlas" -i "https://github.com/kangarooo/Drive-Atlas-Kartoteka" \
      -ts http://timestamp.digicert.com -in "$f" -out "$f.signed"
    mv "$f.signed" "$f"
    echo "signed $f"
  done
  rm -f /tmp/win.pfx
  signed=1
fi

if [ -n "$MACOS_CERT_P12" ]; then
  if ! command -v rcodesign >/dev/null; then
    v=0.29.0
    curl -fsSL "https://github.com/indygreg/apple-platform-rs/releases/download/apple-codesign%2F$v/apple-codesign-$v-x86_64-unknown-linux-musl.tar.gz" | tar -xz -C /tmp
    export PATH="/tmp/apple-codesign-$v-x86_64-unknown-linux-musl:$PATH"
  fi
  echo "$MACOS_CERT_P12" | base64 -d > /tmp/mac.p12
  [ -n "$MACOS_NOTARY_KEY_JSON" ] && printf '%s' "$MACOS_NOTARY_KEY_JSON" > /tmp/notary.json
  for arch in amd64 arm64; do
    work=$(mktemp -d)
    (cd "$work" && unzip -q "$OLDPWD/dist/drive-atlas-macos-$arch.zip")
    rcodesign sign --p12-file /tmp/mac.p12 --p12-password "$MACOS_CERT_PASSWORD" \
      --code-signature-flags runtime "$work/Drive Atlas.app"
    if [ -f /tmp/notary.json ]; then
      rcodesign notary-submit --api-key-file /tmp/notary.json --staple "$work/Drive Atlas.app"
    fi
    rm "dist/drive-atlas-macos-$arch.zip"
    (cd "$work" && zip -qry "$OLDPWD/dist/drive-atlas-macos-$arch.zip" "Drive Atlas.app")
    rcodesign sign --p12-file /tmp/mac.p12 --p12-password "$MACOS_CERT_PASSWORD" \
      --code-signature-flags runtime "dist/drive-atlas-macos-$arch"
    rm -rf "$work"
    echo "signed drive-atlas-macos-$arch.zip and drive-atlas-macos-$arch"
  done
  rm -f /tmp/mac.p12 /tmp/notary.json
  signed=1
fi

if [ "$signed" = 1 ]; then
  (cd dist && rm -f SHA256SUMS && sha256sum * > SHA256SUMS)
else
  echo "No signing certificates configured – downloads are unsigned (see packaging/sign.sh)."
fi
