//go:build linux

package tethys_uniffi

/*
#cgo linux,amd64 LDFLAGS: -L${SRCDIR}/../../lib/linux_amd64 -L${SRCDIR}/../../lib -L${SRCDIR}/../../../target/x86_64-unknown-linux-gnu/release -L${SRCDIR}/../../../target/release -Wl,-rpath,${SRCDIR}/../../lib/linux_amd64 -Wl,-rpath,${SRCDIR}/../../lib -Wl,-rpath,${SRCDIR}/../../../target/x86_64-unknown-linux-gnu/release -Wl,-rpath,${SRCDIR}/../../../target/release -Wl,-rpath,$ORIGIN -Wl,-rpath,$ORIGIN/lib -ltethys_uniffi
#cgo linux,arm64 LDFLAGS: -L${SRCDIR}/../../lib/linux_arm64 -L${SRCDIR}/../../lib -L${SRCDIR}/../../../target/aarch64-unknown-linux-gnu/release -L${SRCDIR}/../../../target/release -Wl,-rpath,${SRCDIR}/../../lib/linux_arm64 -Wl,-rpath,${SRCDIR}/../../lib -Wl,-rpath,${SRCDIR}/../../../target/aarch64-unknown-linux-gnu/release -Wl,-rpath,${SRCDIR}/../../../target/release -Wl,-rpath,$ORIGIN -Wl,-rpath,$ORIGIN/lib -ltethys_uniffi
*/
import "C"
