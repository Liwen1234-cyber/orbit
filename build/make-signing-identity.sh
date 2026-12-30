#!/usr/bin/env bash
# Create the local code-signing identity the macOS build uses.
#
# An ad-hoc signature is fine for a first launch, but its designated requirement
# is the cdhash, which changes on every rebuild: macOS forgets that the user
# allowed Local Network access (and re-prompts) each time. A stable self-signed
# certificate keeps `identifier + certificate root` constant, so the permission
# survives rebuilds. It is still not notarized and Gatekeeper still refuses the
# first launch until the user right-clicks Open.
#
# The keychain password below is a throwaway for a local preview identity; the
# keychain lives in ~/Library/Keychains and is never part of the repository.
set -euo pipefail

KEYCHAIN="$HOME/Library/Keychains/xehn-signing.keychain-db"
# An empty password is deliberate: a locked keychain makes codesign pop a
# password sheet on every build, and in a non-interactive session (the agent,
# a CI runner) that sheet cannot be answered, so the build dies with
# errSecInternalComponent instead.
KEYCHAIN_PASSWORD="${XEHN_SIGNING_KEYCHAIN_PASSWORD-}"
IDENTITY_NAME="XEHN Local Signing"
WORKDIR="$HOME/Library/Application Support/XEHN/signing"
OPENSSL="${OPENSSL:-/opt/homebrew/opt/openssl@3/bin/openssl}"

command -v security >/dev/null || { echo "error: security tool missing" >&2; exit 1; }
[ -x "$OPENSSL" ] || OPENSSL="$(command -v openssl)"
[ -x "$OPENSSL" ] || { echo "error: openssl not found" >&2; exit 1; }

if security find-identity -p codesigning "$KEYCHAIN" 2>/dev/null | grep -q "$IDENTITY_NAME"; then
  echo "identity already present in $KEYCHAIN"
else
  mkdir -p "$WORKDIR"
  chmod 700 "$WORKDIR"
  cat >"$WORKDIR/cert.cnf" <<'EOF'
[req]
distinguished_name = dn
x509_extensions = ext
prompt = no
[dn]
CN = XEHN Local Signing
O = XEHN preview
[ext]
basicConstraints = critical,CA:FALSE
keyUsage = critical,digitalSignature
extendedKeyUsage = critical,codeSigning
subjectKeyIdentifier = hash
EOF
  ( cd "$WORKDIR" && "$OPENSSL" req -x509 -newkey rsa:2048 -nodes -days 3650 \
      -keyout key.pem -out cert.pem -config cert.cnf >/dev/null 2>&1
    # macOS cannot verify PKCS#12 files produced with OpenSSL 3 defaults, so the
    # legacy (3DES/SHA1) encoding is required for the import to succeed.
    "$OPENSSL" pkcs12 -export -inkey key.pem -in cert.pem -name "$IDENTITY_NAME" \
      -out identity.p12 -passout "pass:$KEYCHAIN_PASSWORD" -legacy >/dev/null 2>&1 \
      || "$OPENSSL" pkcs12 -export -inkey key.pem -in cert.pem -name "$IDENTITY_NAME" \
        -out identity.p12 -passout "pass:$KEYCHAIN_PASSWORD" \
        -certpbe PBE-SHA1-3DES -keypbe PBE-SHA1-3DES -macalg sha1 >/dev/null 2>&1
    chmod 600 key.pem identity.p12 )

  security delete-keychain "$KEYCHAIN" 2>/dev/null || true
  security create-keychain -p "$KEYCHAIN_PASSWORD" "$KEYCHAIN"
  # No idle lock: nothing else can unlock it, so it must stay unlocked.
  security set-keychain-settings "$KEYCHAIN"
  security unlock-keychain -p "$KEYCHAIN_PASSWORD" "$KEYCHAIN"
  security import "$WORKDIR/identity.p12" -k "$KEYCHAIN" -P "$KEYCHAIN_PASSWORD" \
    -T /usr/bin/codesign -T /usr/bin/security >/dev/null
  security set-key-partition-list -S apple-tool:,apple:,codesign: -s \
    -k "$KEYCHAIN_PASSWORD" "$KEYCHAIN" >/dev/null 2>&1 || true
  echo "created identity '$IDENTITY_NAME' in $KEYCHAIN"
fi

security unlock-keychain -p "$KEYCHAIN_PASSWORD" "$KEYCHAIN"
EXISTING="$(security list-keychains -d user | sed 's/^[[:space:]]*//; s/"//g' | tr '\n' ' ')"
case " $EXISTING " in
  *"$KEYCHAIN"*) ;;
  *) security list-keychains -d user -s $EXISTING "$KEYCHAIN" ;;
esac

HASH="$(security find-identity -p codesigning "$KEYCHAIN" | awk -v name="$IDENTITY_NAME" '
  /^ *[0-9]+\)/ { hash = $2; $1 = ""; if (index($0, name) > 0) { print hash; exit } }')"
[ -n "$HASH" ] || { echo "error: could not resolve identity hash" >&2; exit 1; }
echo "XEHN_SIGN_IDENTITY=$HASH"
echo "Export it (or leave the build script to find it automatically):"
echo "  export XEHN_SIGN_IDENTITY=$HASH"
