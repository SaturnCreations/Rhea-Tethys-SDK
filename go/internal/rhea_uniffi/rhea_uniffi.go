package rhea_uniffi

// #include <rhea_uniffi.h>
import "C"

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"runtime"
	"sync/atomic"
	"unsafe"
)

// This is needed, because as of go 1.24
// type RustBuffer C.RustBuffer cannot have methods,
// RustBuffer is treated as non-local type
type GoRustBuffer struct {
	inner C.RustBuffer
}

type RustBufferI interface {
	AsReader() *bytes.Reader
	Free()
	ToGoBytes() []byte
	Data() unsafe.Pointer
	Len() uint64
	Capacity() uint64
}

// C.RustBuffer fields exposed as an interface so they can be accessed in different Go packages.
// See https://github.com/golang/go/issues/13467
type ExternalCRustBuffer interface {
	Data() unsafe.Pointer
	Len() uint64
	Capacity() uint64
}

func RustBufferFromC(b C.RustBuffer) ExternalCRustBuffer {
	return GoRustBuffer{
		inner: b,
	}
}

func CFromRustBuffer(b ExternalCRustBuffer) C.RustBuffer {
	return C.RustBuffer{
		capacity: C.uint64_t(b.Capacity()),
		len:      C.uint64_t(b.Len()),
		data:     (*C.uchar)(b.Data()),
	}
}

func RustBufferFromExternal(b ExternalCRustBuffer) GoRustBuffer {
	return GoRustBuffer{
		inner: C.RustBuffer{
			capacity: C.uint64_t(b.Capacity()),
			len:      C.uint64_t(b.Len()),
			data:     (*C.uchar)(b.Data()),
		},
	}
}

func (cb GoRustBuffer) Capacity() uint64 {
	return uint64(cb.inner.capacity)
}

func (cb GoRustBuffer) Len() uint64 {
	return uint64(cb.inner.len)
}

func (cb GoRustBuffer) Data() unsafe.Pointer {
	return unsafe.Pointer(cb.inner.data)
}

func (cb GoRustBuffer) AsReader() *bytes.Reader {
	b := unsafe.Slice((*byte)(cb.inner.data), C.uint64_t(cb.inner.len))
	return bytes.NewReader(b)
}

func (cb GoRustBuffer) Free() {
	rustCall(func(status *C.RustCallStatus) bool {
		C.ffi_rhea_uniffi_rustbuffer_free(cb.inner, status)
		return false
	})
}

func (cb GoRustBuffer) ToGoBytes() []byte {
	return C.GoBytes(unsafe.Pointer(cb.inner.data), C.int(cb.inner.len))
}

func stringToRustBuffer(str string) C.RustBuffer {
	return bytesToRustBuffer([]byte(str))
}

func bytesToRustBuffer(b []byte) C.RustBuffer {
	if len(b) == 0 {
		return C.RustBuffer{}
	}
	// We can pass the pointer along here, as it is pinned
	// for the duration of this call
	foreign := C.ForeignBytes{
		len:  C.int(len(b)),
		data: (*C.uchar)(unsafe.Pointer(&b[0])),
	}

	return rustCall(func(status *C.RustCallStatus) C.RustBuffer {
		return C.ffi_rhea_uniffi_rustbuffer_from_bytes(foreign, status)
	})
}

type BufLifter[GoType any] interface {
	Lift(value RustBufferI) GoType
}

type BufLowerer[GoType any] interface {
	Lower(value GoType) C.RustBuffer
}

type BufReader[GoType any] interface {
	Read(reader io.Reader) GoType
}

type BufWriter[GoType any] interface {
	Write(writer io.Writer, value GoType)
}

func LowerIntoRustBuffer[GoType any](bufWriter BufWriter[GoType], value GoType) C.RustBuffer {
	// This might be not the most efficient way but it does not require knowing allocation size
	// beforehand
	var buffer bytes.Buffer
	bufWriter.Write(&buffer, value)

	bytes, err := io.ReadAll(&buffer)
	if err != nil {
		panic(fmt.Errorf("reading written data: %w", err))
	}
	return bytesToRustBuffer(bytes)
}

func LiftFromRustBuffer[GoType any](bufReader BufReader[GoType], rbuf RustBufferI) GoType {
	defer rbuf.Free()
	reader := rbuf.AsReader()
	item := bufReader.Read(reader)
	if reader.Len() > 0 {
		// TODO: Remove this
		leftover, _ := io.ReadAll(reader)
		panic(fmt.Errorf("Junk remaining in buffer after lifting: %s", string(leftover)))
	}
	return item
}

func rustCallWithError[E any, U any](converter BufReader[E], callback func(*C.RustCallStatus) U) (U, E) {
	var status C.RustCallStatus
	returnValue := callback(&status)
	err := checkCallStatus(converter, status)
	return returnValue, err
}

func checkCallStatus[E any](converter BufReader[E], status C.RustCallStatus) E {
	switch status.code {
	case 0:
		var zero E
		return zero
	case 1:
		return LiftFromRustBuffer(converter, GoRustBuffer{inner: status.errorBuf})
	case 2:
		// when the rust code sees a panic, it tries to construct a rustBuffer
		// with the message.  but if that code panics, then it just sends back
		// an empty buffer.
		if status.errorBuf.len > 0 {
			panic(fmt.Errorf("%s", FfiConverterStringINSTANCE.Lift(GoRustBuffer{inner: status.errorBuf})))
		} else {
			panic(fmt.Errorf("Rust panicked while handling Rust panic"))
		}
	default:
		panic(fmt.Errorf("unknown status code: %d", status.code))
	}
}

func checkCallStatusUnknown(status C.RustCallStatus) error {
	switch status.code {
	case 0:
		return nil
	case 1:
		panic(fmt.Errorf("function not returning an error returned an error"))
	case 2:
		// when the rust code sees a panic, it tries to construct a C.RustBuffer
		// with the message.  but if that code panics, then it just sends back
		// an empty buffer.
		if status.errorBuf.len > 0 {
			panic(fmt.Errorf("%s", FfiConverterStringINSTANCE.Lift(GoRustBuffer{
				inner: status.errorBuf,
			})))
		} else {
			panic(fmt.Errorf("Rust panicked while handling Rust panic"))
		}
	default:
		return fmt.Errorf("unknown status code: %d", status.code)
	}
}

func rustCall[U any](callback func(*C.RustCallStatus) U) U {
	returnValue, err := rustCallWithError[error](nil, callback)
	if err != nil {
		panic(err)
	}
	return returnValue
}

type NativeError interface {
	AsError() error
}

func writeInt8(writer io.Writer, value int8) {
	if err := binary.Write(writer, binary.BigEndian, value); err != nil {
		panic(err)
	}
}

func writeUint8(writer io.Writer, value uint8) {
	if err := binary.Write(writer, binary.BigEndian, value); err != nil {
		panic(err)
	}
}

func writeInt16(writer io.Writer, value int16) {
	if err := binary.Write(writer, binary.BigEndian, value); err != nil {
		panic(err)
	}
}

func writeUint16(writer io.Writer, value uint16) {
	if err := binary.Write(writer, binary.BigEndian, value); err != nil {
		panic(err)
	}
}

func writeInt32(writer io.Writer, value int32) {
	if err := binary.Write(writer, binary.BigEndian, value); err != nil {
		panic(err)
	}
}

func writeUint32(writer io.Writer, value uint32) {
	if err := binary.Write(writer, binary.BigEndian, value); err != nil {
		panic(err)
	}
}

func writeInt64(writer io.Writer, value int64) {
	if err := binary.Write(writer, binary.BigEndian, value); err != nil {
		panic(err)
	}
}

func writeUint64(writer io.Writer, value uint64) {
	if err := binary.Write(writer, binary.BigEndian, value); err != nil {
		panic(err)
	}
}

func writeFloat32(writer io.Writer, value float32) {
	if err := binary.Write(writer, binary.BigEndian, value); err != nil {
		panic(err)
	}
}

func writeFloat64(writer io.Writer, value float64) {
	if err := binary.Write(writer, binary.BigEndian, value); err != nil {
		panic(err)
	}
}

func readInt8(reader io.Reader) int8 {
	var result int8
	if err := binary.Read(reader, binary.BigEndian, &result); err != nil {
		panic(err)
	}
	return result
}

func readUint8(reader io.Reader) uint8 {
	var result uint8
	if err := binary.Read(reader, binary.BigEndian, &result); err != nil {
		panic(err)
	}
	return result
}

func readInt16(reader io.Reader) int16 {
	var result int16
	if err := binary.Read(reader, binary.BigEndian, &result); err != nil {
		panic(err)
	}
	return result
}

func readUint16(reader io.Reader) uint16 {
	var result uint16
	if err := binary.Read(reader, binary.BigEndian, &result); err != nil {
		panic(err)
	}
	return result
}

func readInt32(reader io.Reader) int32 {
	var result int32
	if err := binary.Read(reader, binary.BigEndian, &result); err != nil {
		panic(err)
	}
	return result
}

func readUint32(reader io.Reader) uint32 {
	var result uint32
	if err := binary.Read(reader, binary.BigEndian, &result); err != nil {
		panic(err)
	}
	return result
}

func readInt64(reader io.Reader) int64 {
	var result int64
	if err := binary.Read(reader, binary.BigEndian, &result); err != nil {
		panic(err)
	}
	return result
}

func readUint64(reader io.Reader) uint64 {
	var result uint64
	if err := binary.Read(reader, binary.BigEndian, &result); err != nil {
		panic(err)
	}
	return result
}

func readFloat32(reader io.Reader) float32 {
	var result float32
	if err := binary.Read(reader, binary.BigEndian, &result); err != nil {
		panic(err)
	}
	return result
}

func readFloat64(reader io.Reader) float64 {
	var result float64
	if err := binary.Read(reader, binary.BigEndian, &result); err != nil {
		panic(err)
	}
	return result
}

func init() {

	uniffiCheckChecksums()
}

func uniffiCheckChecksums() {
	// Get the bindings contract version from our ComponentInterface
	bindingsContractVersion := 30
	// Get the scaffolding contract version by calling the into the dylib
	scaffoldingContractVersion := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint32_t {
		return C.ffi_rhea_uniffi_uniffi_contract_version()
	})
	if bindingsContractVersion != int(scaffoldingContractVersion) {
		// If this happens try cleaning and rebuilding your project
		panic("rhea_uniffi: UniFFI contract version mismatch")
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheaclient_close()
		})
		if checksum != 23471 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheaclient_close: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheaclient_delete_version()
		})
		if checksum != 53870 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheaclient_delete_version: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheaclient_download_bytes()
		})
		if checksum != 40916 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheaclient_download_bytes: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheaclient_download_file()
		})
		if checksum != 23948 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheaclient_download_file: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheaclient_execute()
		})
		if checksum != 62577 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheaclient_execute: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheaclient_execute_json()
		})
		if checksum != 7068 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheaclient_execute_json: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheaclient_find_rsl()
		})
		if checksum != 11614 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheaclient_find_rsl: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheaclient_gc_sweep()
		})
		if checksum != 64025 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheaclient_gc_sweep: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheaclient_health()
		})
		if checksum != 27569 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheaclient_health: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheaclient_issue_ref()
		})
		if checksum != 22359 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheaclient_issue_ref: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheaclient_open_download()
		})
		if checksum != 44840 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheaclient_open_download: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheaclient_open_upload()
		})
		if checksum != 46147 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheaclient_open_upload: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheaclient_pin_artifact()
		})
		if checksum != 3838 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheaclient_pin_artifact: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheaclient_ping_us()
		})
		if checksum != 58709 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheaclient_ping_us: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheaclient_pool_stats()
		})
		if checksum != 29370 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheaclient_pool_stats: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheaclient_read_manifest()
		})
		if checksum != 56000 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheaclient_read_manifest: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheaclient_tag_artifact()
		})
		if checksum != 14140 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheaclient_tag_artifact: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheaclient_unpin_artifact()
		})
		if checksum != 45901 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheaclient_unpin_artifact: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheaclient_untag_artifact()
		})
		if checksum != 9201 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheaclient_untag_artifact: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheaclient_upload_bytes()
		})
		if checksum != 13245 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheaclient_upload_bytes: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheaclient_upload_file()
		})
		if checksum != 50905 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheaclient_upload_file: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheaclient_verify_manifest()
		})
		if checksum != 16384 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheaclient_verify_manifest: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheadownloadstream_close()
		})
		if checksum != 6006 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheadownloadstream_close: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheadownloadstream_finish()
		})
		if checksum != 36731 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheadownloadstream_finish: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheadownloadstream_manifest()
		})
		if checksum != 24445 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheadownloadstream_manifest: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheadownloadstream_next_chunk()
		})
		if checksum != 3405 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheadownloadstream_next_chunk: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheauploadstream_abort()
		})
		if checksum != 22078 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheauploadstream_abort: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheauploadstream_bytes_sent()
		})
		if checksum != 64610 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheauploadstream_bytes_sent: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheauploadstream_chunk_size()
		})
		if checksum != 26727 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheauploadstream_chunk_size: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheauploadstream_finish()
		})
		if checksum != 61405 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheauploadstream_finish: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_method_rheauploadstream_write_chunk()
		})
		if checksum != 43027 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_method_rheauploadstream_write_chunk: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_rhea_uniffi_checksum_constructor_rheaclient_connect()
		})
		if checksum != 29428 {
			// If this happens try cleaning and rebuilding your project
			panic("rhea_uniffi: uniffi_rhea_uniffi_checksum_constructor_rheaclient_connect: UniFFI API checksum mismatch")
		}
	}
}

type FfiConverterUint32 struct{}

var FfiConverterUint32INSTANCE = FfiConverterUint32{}

func (FfiConverterUint32) Lower(value uint32) C.uint32_t {
	return C.uint32_t(value)
}

func (FfiConverterUint32) Write(writer io.Writer, value uint32) {
	writeUint32(writer, value)
}

func (FfiConverterUint32) Lift(value C.uint32_t) uint32 {
	return uint32(value)
}

func (FfiConverterUint32) Read(reader io.Reader) uint32 {
	return readUint32(reader)
}

type FfiDestroyerUint32 struct{}

func (FfiDestroyerUint32) Destroy(_ uint32) {}

type FfiConverterUint64 struct{}

var FfiConverterUint64INSTANCE = FfiConverterUint64{}

func (FfiConverterUint64) Lower(value uint64) C.uint64_t {
	return C.uint64_t(value)
}

func (FfiConverterUint64) Write(writer io.Writer, value uint64) {
	writeUint64(writer, value)
}

func (FfiConverterUint64) Lift(value C.uint64_t) uint64 {
	return uint64(value)
}

func (FfiConverterUint64) Read(reader io.Reader) uint64 {
	return readUint64(reader)
}

type FfiDestroyerUint64 struct{}

func (FfiDestroyerUint64) Destroy(_ uint64) {}

type FfiConverterBool struct{}

var FfiConverterBoolINSTANCE = FfiConverterBool{}

func (FfiConverterBool) Lower(value bool) C.int8_t {
	if value {
		return C.int8_t(1)
	}
	return C.int8_t(0)
}

func (FfiConverterBool) Write(writer io.Writer, value bool) {
	if value {
		writeInt8(writer, 1)
	} else {
		writeInt8(writer, 0)
	}
}

func (FfiConverterBool) Lift(value C.int8_t) bool {
	return value != 0
}

func (FfiConverterBool) Read(reader io.Reader) bool {
	return readInt8(reader) != 0
}

type FfiDestroyerBool struct{}

func (FfiDestroyerBool) Destroy(_ bool) {}

type FfiConverterString struct{}

var FfiConverterStringINSTANCE = FfiConverterString{}

func (FfiConverterString) Lift(rb RustBufferI) string {
	defer rb.Free()
	reader := rb.AsReader()
	b, err := io.ReadAll(reader)
	if err != nil {
		panic(fmt.Errorf("reading reader: %w", err))
	}
	return string(b)
}

func (FfiConverterString) Read(reader io.Reader) string {
	length := readInt32(reader)
	buffer := make([]byte, length)
	read_length, err := reader.Read(buffer)
	if err != nil && err != io.EOF {
		panic(err)
	}
	if read_length != int(length) {
		panic(fmt.Errorf("bad read length when reading string, expected %d, read %d", length, read_length))
	}
	return string(buffer)
}

func (FfiConverterString) Lower(value string) C.RustBuffer {
	return stringToRustBuffer(value)
}

func (c FfiConverterString) LowerExternal(value string) ExternalCRustBuffer {
	return RustBufferFromC(stringToRustBuffer(value))
}

func (FfiConverterString) Write(writer io.Writer, value string) {
	if len(value) > math.MaxInt32 {
		panic("String is too large to fit into Int32")
	}

	writeInt32(writer, int32(len(value)))
	write_length, err := io.WriteString(writer, value)
	if err != nil {
		panic(err)
	}
	if write_length != len(value) {
		panic(fmt.Errorf("bad write length when writing string, expected %d, written %d", len(value), write_length))
	}
}

type FfiDestroyerString struct{}

func (FfiDestroyerString) Destroy(_ string) {}

type FfiConverterBytes struct{}

var FfiConverterBytesINSTANCE = FfiConverterBytes{}

func (c FfiConverterBytes) Lower(value []byte) C.RustBuffer {
	return LowerIntoRustBuffer[[]byte](c, value)
}

func (c FfiConverterBytes) LowerExternal(value []byte) ExternalCRustBuffer {
	return RustBufferFromC(c.Lower(value))
}

func (c FfiConverterBytes) Write(writer io.Writer, value []byte) {
	if len(value) > math.MaxInt32 {
		panic("[]byte is too large to fit into Int32")
	}

	writeInt32(writer, int32(len(value)))
	write_length, err := writer.Write(value)
	if err != nil {
		panic(err)
	}
	if write_length != len(value) {
		panic(fmt.Errorf("bad write length when writing []byte, expected %d, written %d", len(value), write_length))
	}
}

func (c FfiConverterBytes) Lift(rb RustBufferI) []byte {
	return LiftFromRustBuffer[[]byte](c, rb)
}

func (c FfiConverterBytes) Read(reader io.Reader) []byte {
	length := readInt32(reader)
	buffer := make([]byte, length)
	read_length, err := reader.Read(buffer)
	if err != nil && err != io.EOF {
		panic(err)
	}
	if read_length != int(length) {
		panic(fmt.Errorf("bad read length when reading []byte, expected %d, read %d", length, read_length))
	}
	return buffer
}

type FfiDestroyerBytes struct{}

func (FfiDestroyerBytes) Destroy(_ []byte) {}

// Below is an implementation of synchronization requirements outlined in the link.
// https://github.com/mozilla/uniffi-rs/blob/0dc031132d9493ca812c3af6e7dd60ad2ea95bf0/uniffi_bindgen/src/bindings/kotlin/templates/ObjectRuntime.kt#L31

type FfiObject struct {
	handle        C.uint64_t
	callCounter   atomic.Int64
	cloneFunction func(C.uint64_t, *C.RustCallStatus) C.uint64_t
	freeFunction  func(C.uint64_t, *C.RustCallStatus)
	destroyed     atomic.Bool
}

func newFfiObject(
	handle C.uint64_t,
	cloneFunction func(C.uint64_t, *C.RustCallStatus) C.uint64_t,
	freeFunction func(C.uint64_t, *C.RustCallStatus),
) FfiObject {
	return FfiObject{
		handle:        handle,
		cloneFunction: cloneFunction,
		freeFunction:  freeFunction,
	}
}

func (ffiObject *FfiObject) incrementPointer(debugName string) C.uint64_t {
	for {
		counter := ffiObject.callCounter.Load()
		if counter <= -1 {
			panic(fmt.Errorf("%v object has already been destroyed", debugName))
		}
		if counter == math.MaxInt64 {
			panic(fmt.Errorf("%v object call counter would overflow", debugName))
		}
		if ffiObject.callCounter.CompareAndSwap(counter, counter+1) {
			break
		}
	}

	return rustCall(func(status *C.RustCallStatus) C.uint64_t {
		return ffiObject.cloneFunction(ffiObject.handle, status)
	})
}

func (ffiObject *FfiObject) decrementPointer() {
	if ffiObject.callCounter.Add(-1) == -1 {
		ffiObject.freeRustArcPtr()
	}
}

func (ffiObject *FfiObject) destroy() {
	if ffiObject.destroyed.CompareAndSwap(false, true) {
		if ffiObject.callCounter.Add(-1) == -1 {
			ffiObject.freeRustArcPtr()
		}
	}
}

func (ffiObject *FfiObject) freeRustArcPtr() {
	if ffiObject.handle == 0 {
		return
	}
	rustCall(func(status *C.RustCallStatus) int32 {
		ffiObject.freeFunction(ffiObject.handle, status)
		return 0
	})
}

// Thread-safe, pooled client for Rhea over mandatory TLS 1.3.
type RheaClientInterface interface {
	// Gracefully closes idle connections and stops the background heartbeat task.
	Close() error
	DeleteVersion(artifactId string, version uint64) error
	// Downloads an artifact into memory with chunk, manifest, and content BLAKE3 verification.
	DownloadBytes(artifactId string, version uint64, options *RheaDownloadOptions) (RheaDownloadBytesResult, error)
	// Streams an artifact directly to disk using constant memory and end-to-end BLAKE3 checks.
	DownloadFile(artifactId string, version uint64, path string, options *RheaDownloadOptions) (RheaDownloadReport, error)
	// Parses, type-checks locally, and executes an RSL script strictly in written order.
	Execute(rsl string) (RheaBatchResult, error)
	// Executes an RSL script and returns the structured batch result serialized as JSON.
	ExecuteJson(rsl string) (string, error)
	// Executes an RSL script containing a `find` statement and returns a paginated result.
	FindRsl(rsl string) (RheaFindPage, error)
	GcSweep(dryRun bool) (RheaGcSweepReport, error)
	// Fetches the server runtime, storage, and replication health snapshot.
	Health() (RheaServerHealth, error)
	// Requests a signed `ArtifactRefV1` token for the given artifact version.
	IssueRef(artifactId string, version uint64, ttlMs uint64) (string, error)
	// Opens an incremental chunk-by-chunk streaming download with per-range, per-chunk,
	// manifest, and full-content BLAKE3 verification.
	OpenDownload(artifactId string, version uint64, options *RheaDownloadOptions) (*RheaDownloadStream, error)
	// Opens an incremental chunk-by-chunk streaming upload using constant `O(chunk_size)` memory
	// and per-chunk + manifest BLAKE3 verification.
	OpenUpload(artifactId string, mediaType string, options *RheaUploadOptions) (*RheaUploadStream, error)
	PinArtifact(artifactId string, version uint64, label string) error
	// Sends a heartbeat ping and returns round-trip latency in microseconds.
	PingUs() (uint64, error)
	// Returns a snapshot of live and idle connection counts.
	PoolStats() RheaPoolStats
	// Reads an artifact manifest and verifies its `RHEA-MANIFEST-V1` BLAKE3 digest locally.
	ReadManifest(artifactId string, version uint64) (RheaManifestInfo, error)
	TagArtifact(artifactId string, version uint64, key string, value string) error
	UnpinArtifact(artifactId string, version uint64, label string) error
	UntagArtifact(artifactId string, version uint64, key string) error
	// Uploads an artifact from an in-memory byte buffer (suitable for smaller objects).
	UploadBytes(artifactId string, mediaType string, data []byte, options *RheaUploadOptions) (RheaUploadReport, error)
	// Streams an artifact directly from disk using constant memory and end-to-end BLAKE3 checks.
	UploadFile(artifactId string, mediaType string, path string, options *RheaUploadOptions) (RheaUploadReport, error)
	// Asks the server to verify the stored chunks and manifest digest of an artifact version.
	VerifyManifest(artifactId string, version uint64) (bool, error)
}

// Thread-safe, pooled client for Rhea over mandatory TLS 1.3.
type RheaClient struct {
	ffiObject FfiObject
}

// Connects to the configured Rhea server(s), warms up the internal pool, and starts
// automatic heartbeats.
func RheaClientConnect(config RheaConfig) (*RheaClient, error) {
	_uniffiRV, _uniffiErr := rustCallWithError[*RheaError](FfiConverterRheaError{}, func(_uniffiStatus *C.RustCallStatus) C.uint64_t {
		return C.uniffi_rhea_uniffi_fn_constructor_rheaclient_connect(FfiConverterRheaConfigINSTANCE.Lower(config), _uniffiStatus)
	})
	if _uniffiErr != nil {
		var _uniffiDefaultValue *RheaClient
		return _uniffiDefaultValue, _uniffiErr
	} else {
		return FfiConverterRheaClientINSTANCE.Lift(_uniffiRV), nil
	}
}

// Gracefully closes idle connections and stops the background heartbeat task.
func (_self *RheaClient) Close() error {
	_pointer := _self.ffiObject.incrementPointer("*RheaClient")
	defer _self.ffiObject.decrementPointer()
	_, _uniffiErr := rustCallWithError[*RheaError](FfiConverterRheaError{}, func(_uniffiStatus *C.RustCallStatus) bool {
		C.uniffi_rhea_uniffi_fn_method_rheaclient_close(
			_pointer, _uniffiStatus)
		return false
	})
	return _uniffiErr.AsError()
}

func (_self *RheaClient) DeleteVersion(artifactId string, version uint64) error {
	_pointer := _self.ffiObject.incrementPointer("*RheaClient")
	defer _self.ffiObject.decrementPointer()
	_, _uniffiErr := rustCallWithError[*RheaError](FfiConverterRheaError{}, func(_uniffiStatus *C.RustCallStatus) bool {
		C.uniffi_rhea_uniffi_fn_method_rheaclient_delete_version(
			_pointer, FfiConverterStringINSTANCE.Lower(artifactId), FfiConverterUint64INSTANCE.Lower(version), _uniffiStatus)
		return false
	})
	return _uniffiErr.AsError()
}

// Downloads an artifact into memory with chunk, manifest, and content BLAKE3 verification.
func (_self *RheaClient) DownloadBytes(artifactId string, version uint64, options *RheaDownloadOptions) (RheaDownloadBytesResult, error) {
	_pointer := _self.ffiObject.incrementPointer("*RheaClient")
	defer _self.ffiObject.decrementPointer()
	_uniffiRV, _uniffiErr := rustCallWithError[*RheaError](FfiConverterRheaError{}, func(_uniffiStatus *C.RustCallStatus) RustBufferI {
		return GoRustBuffer{
			inner: C.uniffi_rhea_uniffi_fn_method_rheaclient_download_bytes(
				_pointer, FfiConverterStringINSTANCE.Lower(artifactId), FfiConverterUint64INSTANCE.Lower(version), FfiConverterOptionalRheaDownloadOptionsINSTANCE.Lower(options), _uniffiStatus),
		}
	})
	if _uniffiErr != nil {
		var _uniffiDefaultValue RheaDownloadBytesResult
		return _uniffiDefaultValue, _uniffiErr
	} else {
		return FfiConverterRheaDownloadBytesResultINSTANCE.Lift(_uniffiRV), nil
	}
}

// Streams an artifact directly to disk using constant memory and end-to-end BLAKE3 checks.
func (_self *RheaClient) DownloadFile(artifactId string, version uint64, path string, options *RheaDownloadOptions) (RheaDownloadReport, error) {
	_pointer := _self.ffiObject.incrementPointer("*RheaClient")
	defer _self.ffiObject.decrementPointer()
	_uniffiRV, _uniffiErr := rustCallWithError[*RheaError](FfiConverterRheaError{}, func(_uniffiStatus *C.RustCallStatus) RustBufferI {
		return GoRustBuffer{
			inner: C.uniffi_rhea_uniffi_fn_method_rheaclient_download_file(
				_pointer, FfiConverterStringINSTANCE.Lower(artifactId), FfiConverterUint64INSTANCE.Lower(version), FfiConverterStringINSTANCE.Lower(path), FfiConverterOptionalRheaDownloadOptionsINSTANCE.Lower(options), _uniffiStatus),
		}
	})
	if _uniffiErr != nil {
		var _uniffiDefaultValue RheaDownloadReport
		return _uniffiDefaultValue, _uniffiErr
	} else {
		return FfiConverterRheaDownloadReportINSTANCE.Lift(_uniffiRV), nil
	}
}

// Parses, type-checks locally, and executes an RSL script strictly in written order.
func (_self *RheaClient) Execute(rsl string) (RheaBatchResult, error) {
	_pointer := _self.ffiObject.incrementPointer("*RheaClient")
	defer _self.ffiObject.decrementPointer()
	_uniffiRV, _uniffiErr := rustCallWithError[*RheaError](FfiConverterRheaError{}, func(_uniffiStatus *C.RustCallStatus) RustBufferI {
		return GoRustBuffer{
			inner: C.uniffi_rhea_uniffi_fn_method_rheaclient_execute(
				_pointer, FfiConverterStringINSTANCE.Lower(rsl), _uniffiStatus),
		}
	})
	if _uniffiErr != nil {
		var _uniffiDefaultValue RheaBatchResult
		return _uniffiDefaultValue, _uniffiErr
	} else {
		return FfiConverterRheaBatchResultINSTANCE.Lift(_uniffiRV), nil
	}
}

// Executes an RSL script and returns the structured batch result serialized as JSON.
func (_self *RheaClient) ExecuteJson(rsl string) (string, error) {
	_pointer := _self.ffiObject.incrementPointer("*RheaClient")
	defer _self.ffiObject.decrementPointer()
	_uniffiRV, _uniffiErr := rustCallWithError[*RheaError](FfiConverterRheaError{}, func(_uniffiStatus *C.RustCallStatus) RustBufferI {
		return GoRustBuffer{
			inner: C.uniffi_rhea_uniffi_fn_method_rheaclient_execute_json(
				_pointer, FfiConverterStringINSTANCE.Lower(rsl), _uniffiStatus),
		}
	})
	if _uniffiErr != nil {
		var _uniffiDefaultValue string
		return _uniffiDefaultValue, _uniffiErr
	} else {
		return FfiConverterStringINSTANCE.Lift(_uniffiRV), nil
	}
}

// Executes an RSL script containing a `find` statement and returns a paginated result.
func (_self *RheaClient) FindRsl(rsl string) (RheaFindPage, error) {
	_pointer := _self.ffiObject.incrementPointer("*RheaClient")
	defer _self.ffiObject.decrementPointer()
	_uniffiRV, _uniffiErr := rustCallWithError[*RheaError](FfiConverterRheaError{}, func(_uniffiStatus *C.RustCallStatus) RustBufferI {
		return GoRustBuffer{
			inner: C.uniffi_rhea_uniffi_fn_method_rheaclient_find_rsl(
				_pointer, FfiConverterStringINSTANCE.Lower(rsl), _uniffiStatus),
		}
	})
	if _uniffiErr != nil {
		var _uniffiDefaultValue RheaFindPage
		return _uniffiDefaultValue, _uniffiErr
	} else {
		return FfiConverterRheaFindPageINSTANCE.Lift(_uniffiRV), nil
	}
}

func (_self *RheaClient) GcSweep(dryRun bool) (RheaGcSweepReport, error) {
	_pointer := _self.ffiObject.incrementPointer("*RheaClient")
	defer _self.ffiObject.decrementPointer()
	_uniffiRV, _uniffiErr := rustCallWithError[*RheaError](FfiConverterRheaError{}, func(_uniffiStatus *C.RustCallStatus) RustBufferI {
		return GoRustBuffer{
			inner: C.uniffi_rhea_uniffi_fn_method_rheaclient_gc_sweep(
				_pointer, FfiConverterBoolINSTANCE.Lower(dryRun), _uniffiStatus),
		}
	})
	if _uniffiErr != nil {
		var _uniffiDefaultValue RheaGcSweepReport
		return _uniffiDefaultValue, _uniffiErr
	} else {
		return FfiConverterRheaGcSweepReportINSTANCE.Lift(_uniffiRV), nil
	}
}

// Fetches the server runtime, storage, and replication health snapshot.
func (_self *RheaClient) Health() (RheaServerHealth, error) {
	_pointer := _self.ffiObject.incrementPointer("*RheaClient")
	defer _self.ffiObject.decrementPointer()
	_uniffiRV, _uniffiErr := rustCallWithError[*RheaError](FfiConverterRheaError{}, func(_uniffiStatus *C.RustCallStatus) RustBufferI {
		return GoRustBuffer{
			inner: C.uniffi_rhea_uniffi_fn_method_rheaclient_health(
				_pointer, _uniffiStatus),
		}
	})
	if _uniffiErr != nil {
		var _uniffiDefaultValue RheaServerHealth
		return _uniffiDefaultValue, _uniffiErr
	} else {
		return FfiConverterRheaServerHealthINSTANCE.Lift(_uniffiRV), nil
	}
}

// Requests a signed `ArtifactRefV1` token for the given artifact version.
func (_self *RheaClient) IssueRef(artifactId string, version uint64, ttlMs uint64) (string, error) {
	_pointer := _self.ffiObject.incrementPointer("*RheaClient")
	defer _self.ffiObject.decrementPointer()
	_uniffiRV, _uniffiErr := rustCallWithError[*RheaError](FfiConverterRheaError{}, func(_uniffiStatus *C.RustCallStatus) RustBufferI {
		return GoRustBuffer{
			inner: C.uniffi_rhea_uniffi_fn_method_rheaclient_issue_ref(
				_pointer, FfiConverterStringINSTANCE.Lower(artifactId), FfiConverterUint64INSTANCE.Lower(version), FfiConverterUint64INSTANCE.Lower(ttlMs), _uniffiStatus),
		}
	})
	if _uniffiErr != nil {
		var _uniffiDefaultValue string
		return _uniffiDefaultValue, _uniffiErr
	} else {
		return FfiConverterStringINSTANCE.Lift(_uniffiRV), nil
	}
}

// Opens an incremental chunk-by-chunk streaming download with per-range, per-chunk,
// manifest, and full-content BLAKE3 verification.
func (_self *RheaClient) OpenDownload(artifactId string, version uint64, options *RheaDownloadOptions) (*RheaDownloadStream, error) {
	_pointer := _self.ffiObject.incrementPointer("*RheaClient")
	defer _self.ffiObject.decrementPointer()
	_uniffiRV, _uniffiErr := rustCallWithError[*RheaError](FfiConverterRheaError{}, func(_uniffiStatus *C.RustCallStatus) C.uint64_t {
		return C.uniffi_rhea_uniffi_fn_method_rheaclient_open_download(
			_pointer, FfiConverterStringINSTANCE.Lower(artifactId), FfiConverterUint64INSTANCE.Lower(version), FfiConverterOptionalRheaDownloadOptionsINSTANCE.Lower(options), _uniffiStatus)
	})
	if _uniffiErr != nil {
		var _uniffiDefaultValue *RheaDownloadStream
		return _uniffiDefaultValue, _uniffiErr
	} else {
		return FfiConverterRheaDownloadStreamINSTANCE.Lift(_uniffiRV), nil
	}
}

// Opens an incremental chunk-by-chunk streaming upload using constant `O(chunk_size)` memory
// and per-chunk + manifest BLAKE3 verification.
func (_self *RheaClient) OpenUpload(artifactId string, mediaType string, options *RheaUploadOptions) (*RheaUploadStream, error) {
	_pointer := _self.ffiObject.incrementPointer("*RheaClient")
	defer _self.ffiObject.decrementPointer()
	_uniffiRV, _uniffiErr := rustCallWithError[*RheaError](FfiConverterRheaError{}, func(_uniffiStatus *C.RustCallStatus) C.uint64_t {
		return C.uniffi_rhea_uniffi_fn_method_rheaclient_open_upload(
			_pointer, FfiConverterStringINSTANCE.Lower(artifactId), FfiConverterStringINSTANCE.Lower(mediaType), FfiConverterOptionalRheaUploadOptionsINSTANCE.Lower(options), _uniffiStatus)
	})
	if _uniffiErr != nil {
		var _uniffiDefaultValue *RheaUploadStream
		return _uniffiDefaultValue, _uniffiErr
	} else {
		return FfiConverterRheaUploadStreamINSTANCE.Lift(_uniffiRV), nil
	}
}

func (_self *RheaClient) PinArtifact(artifactId string, version uint64, label string) error {
	_pointer := _self.ffiObject.incrementPointer("*RheaClient")
	defer _self.ffiObject.decrementPointer()
	_, _uniffiErr := rustCallWithError[*RheaError](FfiConverterRheaError{}, func(_uniffiStatus *C.RustCallStatus) bool {
		C.uniffi_rhea_uniffi_fn_method_rheaclient_pin_artifact(
			_pointer, FfiConverterStringINSTANCE.Lower(artifactId), FfiConverterUint64INSTANCE.Lower(version), FfiConverterStringINSTANCE.Lower(label), _uniffiStatus)
		return false
	})
	return _uniffiErr.AsError()
}

// Sends a heartbeat ping and returns round-trip latency in microseconds.
func (_self *RheaClient) PingUs() (uint64, error) {
	_pointer := _self.ffiObject.incrementPointer("*RheaClient")
	defer _self.ffiObject.decrementPointer()
	_uniffiRV, _uniffiErr := rustCallWithError[*RheaError](FfiConverterRheaError{}, func(_uniffiStatus *C.RustCallStatus) C.uint64_t {
		return C.uniffi_rhea_uniffi_fn_method_rheaclient_ping_us(
			_pointer, _uniffiStatus)
	})
	if _uniffiErr != nil {
		var _uniffiDefaultValue uint64
		return _uniffiDefaultValue, _uniffiErr
	} else {
		return FfiConverterUint64INSTANCE.Lift(_uniffiRV), nil
	}
}

// Returns a snapshot of live and idle connection counts.
func (_self *RheaClient) PoolStats() RheaPoolStats {
	_pointer := _self.ffiObject.incrementPointer("*RheaClient")
	defer _self.ffiObject.decrementPointer()
	return FfiConverterRheaPoolStatsINSTANCE.Lift(rustCall(func(_uniffiStatus *C.RustCallStatus) RustBufferI {
		return GoRustBuffer{
			inner: C.uniffi_rhea_uniffi_fn_method_rheaclient_pool_stats(
				_pointer, _uniffiStatus),
		}
	}))
}

// Reads an artifact manifest and verifies its `RHEA-MANIFEST-V1` BLAKE3 digest locally.
func (_self *RheaClient) ReadManifest(artifactId string, version uint64) (RheaManifestInfo, error) {
	_pointer := _self.ffiObject.incrementPointer("*RheaClient")
	defer _self.ffiObject.decrementPointer()
	_uniffiRV, _uniffiErr := rustCallWithError[*RheaError](FfiConverterRheaError{}, func(_uniffiStatus *C.RustCallStatus) RustBufferI {
		return GoRustBuffer{
			inner: C.uniffi_rhea_uniffi_fn_method_rheaclient_read_manifest(
				_pointer, FfiConverterStringINSTANCE.Lower(artifactId), FfiConverterUint64INSTANCE.Lower(version), _uniffiStatus),
		}
	})
	if _uniffiErr != nil {
		var _uniffiDefaultValue RheaManifestInfo
		return _uniffiDefaultValue, _uniffiErr
	} else {
		return FfiConverterRheaManifestInfoINSTANCE.Lift(_uniffiRV), nil
	}
}

func (_self *RheaClient) TagArtifact(artifactId string, version uint64, key string, value string) error {
	_pointer := _self.ffiObject.incrementPointer("*RheaClient")
	defer _self.ffiObject.decrementPointer()
	_, _uniffiErr := rustCallWithError[*RheaError](FfiConverterRheaError{}, func(_uniffiStatus *C.RustCallStatus) bool {
		C.uniffi_rhea_uniffi_fn_method_rheaclient_tag_artifact(
			_pointer, FfiConverterStringINSTANCE.Lower(artifactId), FfiConverterUint64INSTANCE.Lower(version), FfiConverterStringINSTANCE.Lower(key), FfiConverterStringINSTANCE.Lower(value), _uniffiStatus)
		return false
	})
	return _uniffiErr.AsError()
}

func (_self *RheaClient) UnpinArtifact(artifactId string, version uint64, label string) error {
	_pointer := _self.ffiObject.incrementPointer("*RheaClient")
	defer _self.ffiObject.decrementPointer()
	_, _uniffiErr := rustCallWithError[*RheaError](FfiConverterRheaError{}, func(_uniffiStatus *C.RustCallStatus) bool {
		C.uniffi_rhea_uniffi_fn_method_rheaclient_unpin_artifact(
			_pointer, FfiConverterStringINSTANCE.Lower(artifactId), FfiConverterUint64INSTANCE.Lower(version), FfiConverterStringINSTANCE.Lower(label), _uniffiStatus)
		return false
	})
	return _uniffiErr.AsError()
}

func (_self *RheaClient) UntagArtifact(artifactId string, version uint64, key string) error {
	_pointer := _self.ffiObject.incrementPointer("*RheaClient")
	defer _self.ffiObject.decrementPointer()
	_, _uniffiErr := rustCallWithError[*RheaError](FfiConverterRheaError{}, func(_uniffiStatus *C.RustCallStatus) bool {
		C.uniffi_rhea_uniffi_fn_method_rheaclient_untag_artifact(
			_pointer, FfiConverterStringINSTANCE.Lower(artifactId), FfiConverterUint64INSTANCE.Lower(version), FfiConverterStringINSTANCE.Lower(key), _uniffiStatus)
		return false
	})
	return _uniffiErr.AsError()
}

// Uploads an artifact from an in-memory byte buffer (suitable for smaller objects).
func (_self *RheaClient) UploadBytes(artifactId string, mediaType string, data []byte, options *RheaUploadOptions) (RheaUploadReport, error) {
	_pointer := _self.ffiObject.incrementPointer("*RheaClient")
	defer _self.ffiObject.decrementPointer()
	_uniffiRV, _uniffiErr := rustCallWithError[*RheaError](FfiConverterRheaError{}, func(_uniffiStatus *C.RustCallStatus) RustBufferI {
		return GoRustBuffer{
			inner: C.uniffi_rhea_uniffi_fn_method_rheaclient_upload_bytes(
				_pointer, FfiConverterStringINSTANCE.Lower(artifactId), FfiConverterStringINSTANCE.Lower(mediaType), FfiConverterBytesINSTANCE.Lower(data), FfiConverterOptionalRheaUploadOptionsINSTANCE.Lower(options), _uniffiStatus),
		}
	})
	if _uniffiErr != nil {
		var _uniffiDefaultValue RheaUploadReport
		return _uniffiDefaultValue, _uniffiErr
	} else {
		return FfiConverterRheaUploadReportINSTANCE.Lift(_uniffiRV), nil
	}
}

// Streams an artifact directly from disk using constant memory and end-to-end BLAKE3 checks.
func (_self *RheaClient) UploadFile(artifactId string, mediaType string, path string, options *RheaUploadOptions) (RheaUploadReport, error) {
	_pointer := _self.ffiObject.incrementPointer("*RheaClient")
	defer _self.ffiObject.decrementPointer()
	_uniffiRV, _uniffiErr := rustCallWithError[*RheaError](FfiConverterRheaError{}, func(_uniffiStatus *C.RustCallStatus) RustBufferI {
		return GoRustBuffer{
			inner: C.uniffi_rhea_uniffi_fn_method_rheaclient_upload_file(
				_pointer, FfiConverterStringINSTANCE.Lower(artifactId), FfiConverterStringINSTANCE.Lower(mediaType), FfiConverterStringINSTANCE.Lower(path), FfiConverterOptionalRheaUploadOptionsINSTANCE.Lower(options), _uniffiStatus),
		}
	})
	if _uniffiErr != nil {
		var _uniffiDefaultValue RheaUploadReport
		return _uniffiDefaultValue, _uniffiErr
	} else {
		return FfiConverterRheaUploadReportINSTANCE.Lift(_uniffiRV), nil
	}
}

// Asks the server to verify the stored chunks and manifest digest of an artifact version.
func (_self *RheaClient) VerifyManifest(artifactId string, version uint64) (bool, error) {
	_pointer := _self.ffiObject.incrementPointer("*RheaClient")
	defer _self.ffiObject.decrementPointer()
	_uniffiRV, _uniffiErr := rustCallWithError[*RheaError](FfiConverterRheaError{}, func(_uniffiStatus *C.RustCallStatus) C.int8_t {
		return C.uniffi_rhea_uniffi_fn_method_rheaclient_verify_manifest(
			_pointer, FfiConverterStringINSTANCE.Lower(artifactId), FfiConverterUint64INSTANCE.Lower(version), _uniffiStatus)
	})
	if _uniffiErr != nil {
		var _uniffiDefaultValue bool
		return _uniffiDefaultValue, _uniffiErr
	} else {
		return FfiConverterBoolINSTANCE.Lift(_uniffiRV), nil
	}
}
func (object *RheaClient) Destroy() {
	runtime.SetFinalizer(object, nil)
	object.ffiObject.destroy()
}

type FfiConverterRheaClient struct{}

var FfiConverterRheaClientINSTANCE = FfiConverterRheaClient{}

func (c FfiConverterRheaClient) Lift(handle C.uint64_t) *RheaClient {
	result := &RheaClient{
		newFfiObject(
			handle,
			func(handle C.uint64_t, status *C.RustCallStatus) C.uint64_t {
				return C.uniffi_rhea_uniffi_fn_clone_rheaclient(handle, status)
			},
			func(handle C.uint64_t, status *C.RustCallStatus) {
				C.uniffi_rhea_uniffi_fn_free_rheaclient(handle, status)
			},
		),
	}
	runtime.SetFinalizer(result, (*RheaClient).Destroy)
	return result
}

func (c FfiConverterRheaClient) Read(reader io.Reader) *RheaClient {
	return c.Lift(C.uint64_t(readUint64(reader)))
}

func (c FfiConverterRheaClient) Lower(value *RheaClient) C.uint64_t {
	// TODO: this is bad - all synchronization from ObjectRuntime.go is discarded here,
	// because the handle will be decremented immediately after this function returns,
	// and someone will be left holding onto a non-locked handle.
	handle := value.ffiObject.incrementPointer("*RheaClient")
	defer value.ffiObject.decrementPointer()
	return handle
}

func (c FfiConverterRheaClient) Write(writer io.Writer, value *RheaClient) {
	writeUint64(writer, uint64(c.Lower(value)))
}

func LiftFromExternalRheaClient(handle uint64) *RheaClient {
	return FfiConverterRheaClientINSTANCE.Lift(C.uint64_t(handle))
}

func LowerToExternalRheaClient(value *RheaClient) uint64 {
	return uint64(FfiConverterRheaClientINSTANCE.Lower(value))
}

type FfiDestroyerRheaClient struct{}

func (_ FfiDestroyerRheaClient) Destroy(value *RheaClient) {
	value.Destroy()
}

// Incremental streaming download handle that verifies every chunk, manifest, and full content via BLAKE3.
type RheaDownloadStreamInterface interface {
	// Releases the download stream immediately.
	Close() error
	// Verifies completion and returns the final download report after all chunks have been read.
	Finish() (RheaDownloadReport, error)
	// Returns the locally verified manifest metadata for this download stream.
	Manifest() RheaManifestInfo
	// Reads and verifies the next chunk, returning `None` once all chunks have been consumed.
	NextChunk() (*[]byte, error)
}

// Incremental streaming download handle that verifies every chunk, manifest, and full content via BLAKE3.
type RheaDownloadStream struct {
	ffiObject FfiObject
}

// Releases the download stream immediately.
func (_self *RheaDownloadStream) Close() error {
	_pointer := _self.ffiObject.incrementPointer("*RheaDownloadStream")
	defer _self.ffiObject.decrementPointer()
	_, _uniffiErr := rustCallWithError[*RheaError](FfiConverterRheaError{}, func(_uniffiStatus *C.RustCallStatus) bool {
		C.uniffi_rhea_uniffi_fn_method_rheadownloadstream_close(
			_pointer, _uniffiStatus)
		return false
	})
	return _uniffiErr.AsError()
}

// Verifies completion and returns the final download report after all chunks have been read.
func (_self *RheaDownloadStream) Finish() (RheaDownloadReport, error) {
	_pointer := _self.ffiObject.incrementPointer("*RheaDownloadStream")
	defer _self.ffiObject.decrementPointer()
	_uniffiRV, _uniffiErr := rustCallWithError[*RheaError](FfiConverterRheaError{}, func(_uniffiStatus *C.RustCallStatus) RustBufferI {
		return GoRustBuffer{
			inner: C.uniffi_rhea_uniffi_fn_method_rheadownloadstream_finish(
				_pointer, _uniffiStatus),
		}
	})
	if _uniffiErr != nil {
		var _uniffiDefaultValue RheaDownloadReport
		return _uniffiDefaultValue, _uniffiErr
	} else {
		return FfiConverterRheaDownloadReportINSTANCE.Lift(_uniffiRV), nil
	}
}

// Returns the locally verified manifest metadata for this download stream.
func (_self *RheaDownloadStream) Manifest() RheaManifestInfo {
	_pointer := _self.ffiObject.incrementPointer("*RheaDownloadStream")
	defer _self.ffiObject.decrementPointer()
	return FfiConverterRheaManifestInfoINSTANCE.Lift(rustCall(func(_uniffiStatus *C.RustCallStatus) RustBufferI {
		return GoRustBuffer{
			inner: C.uniffi_rhea_uniffi_fn_method_rheadownloadstream_manifest(
				_pointer, _uniffiStatus),
		}
	}))
}

// Reads and verifies the next chunk, returning `None` once all chunks have been consumed.
func (_self *RheaDownloadStream) NextChunk() (*[]byte, error) {
	_pointer := _self.ffiObject.incrementPointer("*RheaDownloadStream")
	defer _self.ffiObject.decrementPointer()
	_uniffiRV, _uniffiErr := rustCallWithError[*RheaError](FfiConverterRheaError{}, func(_uniffiStatus *C.RustCallStatus) RustBufferI {
		return GoRustBuffer{
			inner: C.uniffi_rhea_uniffi_fn_method_rheadownloadstream_next_chunk(
				_pointer, _uniffiStatus),
		}
	})
	if _uniffiErr != nil {
		var _uniffiDefaultValue *[]byte
		return _uniffiDefaultValue, _uniffiErr
	} else {
		return FfiConverterOptionalBytesINSTANCE.Lift(_uniffiRV), nil
	}
}
func (object *RheaDownloadStream) Destroy() {
	runtime.SetFinalizer(object, nil)
	object.ffiObject.destroy()
}

type FfiConverterRheaDownloadStream struct{}

var FfiConverterRheaDownloadStreamINSTANCE = FfiConverterRheaDownloadStream{}

func (c FfiConverterRheaDownloadStream) Lift(handle C.uint64_t) *RheaDownloadStream {
	result := &RheaDownloadStream{
		newFfiObject(
			handle,
			func(handle C.uint64_t, status *C.RustCallStatus) C.uint64_t {
				return C.uniffi_rhea_uniffi_fn_clone_rheadownloadstream(handle, status)
			},
			func(handle C.uint64_t, status *C.RustCallStatus) {
				C.uniffi_rhea_uniffi_fn_free_rheadownloadstream(handle, status)
			},
		),
	}
	runtime.SetFinalizer(result, (*RheaDownloadStream).Destroy)
	return result
}

func (c FfiConverterRheaDownloadStream) Read(reader io.Reader) *RheaDownloadStream {
	return c.Lift(C.uint64_t(readUint64(reader)))
}

func (c FfiConverterRheaDownloadStream) Lower(value *RheaDownloadStream) C.uint64_t {
	// TODO: this is bad - all synchronization from ObjectRuntime.go is discarded here,
	// because the handle will be decremented immediately after this function returns,
	// and someone will be left holding onto a non-locked handle.
	handle := value.ffiObject.incrementPointer("*RheaDownloadStream")
	defer value.ffiObject.decrementPointer()
	return handle
}

func (c FfiConverterRheaDownloadStream) Write(writer io.Writer, value *RheaDownloadStream) {
	writeUint64(writer, uint64(c.Lower(value)))
}

func LiftFromExternalRheaDownloadStream(handle uint64) *RheaDownloadStream {
	return FfiConverterRheaDownloadStreamINSTANCE.Lift(C.uint64_t(handle))
}

func LowerToExternalRheaDownloadStream(value *RheaDownloadStream) uint64 {
	return uint64(FfiConverterRheaDownloadStreamINSTANCE.Lower(value))
}

type FfiDestroyerRheaDownloadStream struct{}

func (_ FfiDestroyerRheaDownloadStream) Destroy(value *RheaDownloadStream) {
	value.Destroy()
}

// Incremental streaming upload handle that verifies every chunk and the sealed manifest via BLAKE3.
type RheaUploadStreamInterface interface {
	// Aborts an unfinished upload stream and releases its underlying pooled connection.
	Abort() error
	// Total payload bytes acknowledged by the server so far.
	BytesSent() uint64
	// Maximum negotiated chunk size in bytes for this upload stream.
	ChunkSize() uint32
	// Seals the uploaded artifact on the server and verifies full content and manifest BLAKE3.
	Finish() (RheaUploadReport, error)
	// Uploads a byte slice as one or more frame-sized chunks, verifying every server BLAKE3 ack.
	WriteChunk(data []byte) ([]RheaChunkUploadAck, error)
}

// Incremental streaming upload handle that verifies every chunk and the sealed manifest via BLAKE3.
type RheaUploadStream struct {
	ffiObject FfiObject
}

// Aborts an unfinished upload stream and releases its underlying pooled connection.
func (_self *RheaUploadStream) Abort() error {
	_pointer := _self.ffiObject.incrementPointer("*RheaUploadStream")
	defer _self.ffiObject.decrementPointer()
	_, _uniffiErr := rustCallWithError[*RheaError](FfiConverterRheaError{}, func(_uniffiStatus *C.RustCallStatus) bool {
		C.uniffi_rhea_uniffi_fn_method_rheauploadstream_abort(
			_pointer, _uniffiStatus)
		return false
	})
	return _uniffiErr.AsError()
}

// Total payload bytes acknowledged by the server so far.
func (_self *RheaUploadStream) BytesSent() uint64 {
	_pointer := _self.ffiObject.incrementPointer("*RheaUploadStream")
	defer _self.ffiObject.decrementPointer()
	return FfiConverterUint64INSTANCE.Lift(rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint64_t {
		return C.uniffi_rhea_uniffi_fn_method_rheauploadstream_bytes_sent(
			_pointer, _uniffiStatus)
	}))
}

// Maximum negotiated chunk size in bytes for this upload stream.
func (_self *RheaUploadStream) ChunkSize() uint32 {
	_pointer := _self.ffiObject.incrementPointer("*RheaUploadStream")
	defer _self.ffiObject.decrementPointer()
	return FfiConverterUint32INSTANCE.Lift(rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint32_t {
		return C.uniffi_rhea_uniffi_fn_method_rheauploadstream_chunk_size(
			_pointer, _uniffiStatus)
	}))
}

// Seals the uploaded artifact on the server and verifies full content and manifest BLAKE3.
func (_self *RheaUploadStream) Finish() (RheaUploadReport, error) {
	_pointer := _self.ffiObject.incrementPointer("*RheaUploadStream")
	defer _self.ffiObject.decrementPointer()
	_uniffiRV, _uniffiErr := rustCallWithError[*RheaError](FfiConverterRheaError{}, func(_uniffiStatus *C.RustCallStatus) RustBufferI {
		return GoRustBuffer{
			inner: C.uniffi_rhea_uniffi_fn_method_rheauploadstream_finish(
				_pointer, _uniffiStatus),
		}
	})
	if _uniffiErr != nil {
		var _uniffiDefaultValue RheaUploadReport
		return _uniffiDefaultValue, _uniffiErr
	} else {
		return FfiConverterRheaUploadReportINSTANCE.Lift(_uniffiRV), nil
	}
}

// Uploads a byte slice as one or more frame-sized chunks, verifying every server BLAKE3 ack.
func (_self *RheaUploadStream) WriteChunk(data []byte) ([]RheaChunkUploadAck, error) {
	_pointer := _self.ffiObject.incrementPointer("*RheaUploadStream")
	defer _self.ffiObject.decrementPointer()
	_uniffiRV, _uniffiErr := rustCallWithError[*RheaError](FfiConverterRheaError{}, func(_uniffiStatus *C.RustCallStatus) RustBufferI {
		return GoRustBuffer{
			inner: C.uniffi_rhea_uniffi_fn_method_rheauploadstream_write_chunk(
				_pointer, FfiConverterBytesINSTANCE.Lower(data), _uniffiStatus),
		}
	})
	if _uniffiErr != nil {
		var _uniffiDefaultValue []RheaChunkUploadAck
		return _uniffiDefaultValue, _uniffiErr
	} else {
		return FfiConverterSequenceRheaChunkUploadAckINSTANCE.Lift(_uniffiRV), nil
	}
}
func (object *RheaUploadStream) Destroy() {
	runtime.SetFinalizer(object, nil)
	object.ffiObject.destroy()
}

type FfiConverterRheaUploadStream struct{}

var FfiConverterRheaUploadStreamINSTANCE = FfiConverterRheaUploadStream{}

func (c FfiConverterRheaUploadStream) Lift(handle C.uint64_t) *RheaUploadStream {
	result := &RheaUploadStream{
		newFfiObject(
			handle,
			func(handle C.uint64_t, status *C.RustCallStatus) C.uint64_t {
				return C.uniffi_rhea_uniffi_fn_clone_rheauploadstream(handle, status)
			},
			func(handle C.uint64_t, status *C.RustCallStatus) {
				C.uniffi_rhea_uniffi_fn_free_rheauploadstream(handle, status)
			},
		),
	}
	runtime.SetFinalizer(result, (*RheaUploadStream).Destroy)
	return result
}

func (c FfiConverterRheaUploadStream) Read(reader io.Reader) *RheaUploadStream {
	return c.Lift(C.uint64_t(readUint64(reader)))
}

func (c FfiConverterRheaUploadStream) Lower(value *RheaUploadStream) C.uint64_t {
	// TODO: this is bad - all synchronization from ObjectRuntime.go is discarded here,
	// because the handle will be decremented immediately after this function returns,
	// and someone will be left holding onto a non-locked handle.
	handle := value.ffiObject.incrementPointer("*RheaUploadStream")
	defer value.ffiObject.decrementPointer()
	return handle
}

func (c FfiConverterRheaUploadStream) Write(writer io.Writer, value *RheaUploadStream) {
	writeUint64(writer, uint64(c.Lower(value)))
}

func LiftFromExternalRheaUploadStream(handle uint64) *RheaUploadStream {
	return FfiConverterRheaUploadStreamINSTANCE.Lift(C.uint64_t(handle))
}

func LowerToExternalRheaUploadStream(value *RheaUploadStream) uint64 {
	return uint64(FfiConverterRheaUploadStreamINSTANCE.Lower(value))
}

type FfiDestroyerRheaUploadStream struct{}

func (_ FfiDestroyerRheaUploadStream) Destroy(value *RheaUploadStream) {
	value.Destroy()
}

type RheaBatchResult struct {
	Steps []RheaStepResult
}

func (r *RheaBatchResult) Destroy() {
	FfiDestroyerSequenceRheaStepResult{}.Destroy(r.Steps)
}

type FfiConverterRheaBatchResult struct{}

var FfiConverterRheaBatchResultINSTANCE = FfiConverterRheaBatchResult{}

func (c FfiConverterRheaBatchResult) Lift(rb RustBufferI) RheaBatchResult {
	return LiftFromRustBuffer[RheaBatchResult](c, rb)
}

func (c FfiConverterRheaBatchResult) Read(reader io.Reader) RheaBatchResult {
	return RheaBatchResult{
		FfiConverterSequenceRheaStepResultINSTANCE.Read(reader),
	}
}

func (c FfiConverterRheaBatchResult) Lower(value RheaBatchResult) C.RustBuffer {
	return LowerIntoRustBuffer[RheaBatchResult](c, value)
}

func (c FfiConverterRheaBatchResult) LowerExternal(value RheaBatchResult) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[RheaBatchResult](c, value))
}

func (c FfiConverterRheaBatchResult) Write(writer io.Writer, value RheaBatchResult) {
	FfiConverterSequenceRheaStepResultINSTANCE.Write(writer, value.Steps)
}

type FfiDestroyerRheaBatchResult struct{}

func (_ FfiDestroyerRheaBatchResult) Destroy(value RheaBatchResult) {
	value.Destroy()
}

type RheaChunkUploadAck struct {
	Seq          uint64
	DigestHex    string
	Len          uint64
	Deduplicated bool
}

func (r *RheaChunkUploadAck) Destroy() {
	FfiDestroyerUint64{}.Destroy(r.Seq)
	FfiDestroyerString{}.Destroy(r.DigestHex)
	FfiDestroyerUint64{}.Destroy(r.Len)
	FfiDestroyerBool{}.Destroy(r.Deduplicated)
}

type FfiConverterRheaChunkUploadAck struct{}

var FfiConverterRheaChunkUploadAckINSTANCE = FfiConverterRheaChunkUploadAck{}

func (c FfiConverterRheaChunkUploadAck) Lift(rb RustBufferI) RheaChunkUploadAck {
	return LiftFromRustBuffer[RheaChunkUploadAck](c, rb)
}

func (c FfiConverterRheaChunkUploadAck) Read(reader io.Reader) RheaChunkUploadAck {
	return RheaChunkUploadAck{
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterBoolINSTANCE.Read(reader),
	}
}

func (c FfiConverterRheaChunkUploadAck) Lower(value RheaChunkUploadAck) C.RustBuffer {
	return LowerIntoRustBuffer[RheaChunkUploadAck](c, value)
}

func (c FfiConverterRheaChunkUploadAck) LowerExternal(value RheaChunkUploadAck) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[RheaChunkUploadAck](c, value))
}

func (c FfiConverterRheaChunkUploadAck) Write(writer io.Writer, value RheaChunkUploadAck) {
	FfiConverterUint64INSTANCE.Write(writer, value.Seq)
	FfiConverterStringINSTANCE.Write(writer, value.DigestHex)
	FfiConverterUint64INSTANCE.Write(writer, value.Len)
	FfiConverterBoolINSTANCE.Write(writer, value.Deduplicated)
}

type FfiDestroyerRheaChunkUploadAck struct{}

func (_ FfiDestroyerRheaChunkUploadAck) Destroy(value RheaChunkUploadAck) {
	value.Destroy()
}

type RheaConfig struct {
	Addr                string
	ServerPubkeyHex     string
	ExtraEndpoints      []RheaEndpoint
	CaPem               *string
	CaPemFile           *string
	ServerName          *string
	IdentityPem         *string
	IdentityPemFile     *string
	MtlsCertPem         *string
	MtlsKeyPem          *string
	MtlsCertFile        *string
	MtlsKeyFile         *string
	SharedSecret        *[]byte
	TcpNodelay          *bool
	ConnectTimeoutMs    *uint64
	HandshakeTimeoutMs  *uint64
	OperationTimeoutMs  *uint64
	HeartbeatIntervalMs *uint64
	MinConnections      *uint32
	MaxConnections      *uint32
	MaxFramePayload     *uint32
	MaxRetries          *uint32
}

func (r *RheaConfig) Destroy() {
	FfiDestroyerString{}.Destroy(r.Addr)
	FfiDestroyerString{}.Destroy(r.ServerPubkeyHex)
	FfiDestroyerSequenceRheaEndpoint{}.Destroy(r.ExtraEndpoints)
	FfiDestroyerOptionalString{}.Destroy(r.CaPem)
	FfiDestroyerOptionalString{}.Destroy(r.CaPemFile)
	FfiDestroyerOptionalString{}.Destroy(r.ServerName)
	FfiDestroyerOptionalString{}.Destroy(r.IdentityPem)
	FfiDestroyerOptionalString{}.Destroy(r.IdentityPemFile)
	FfiDestroyerOptionalString{}.Destroy(r.MtlsCertPem)
	FfiDestroyerOptionalString{}.Destroy(r.MtlsKeyPem)
	FfiDestroyerOptionalString{}.Destroy(r.MtlsCertFile)
	FfiDestroyerOptionalString{}.Destroy(r.MtlsKeyFile)
	FfiDestroyerOptionalBytes{}.Destroy(r.SharedSecret)
	FfiDestroyerOptionalBool{}.Destroy(r.TcpNodelay)
	FfiDestroyerOptionalUint64{}.Destroy(r.ConnectTimeoutMs)
	FfiDestroyerOptionalUint64{}.Destroy(r.HandshakeTimeoutMs)
	FfiDestroyerOptionalUint64{}.Destroy(r.OperationTimeoutMs)
	FfiDestroyerOptionalUint64{}.Destroy(r.HeartbeatIntervalMs)
	FfiDestroyerOptionalUint32{}.Destroy(r.MinConnections)
	FfiDestroyerOptionalUint32{}.Destroy(r.MaxConnections)
	FfiDestroyerOptionalUint32{}.Destroy(r.MaxFramePayload)
	FfiDestroyerOptionalUint32{}.Destroy(r.MaxRetries)
}

type FfiConverterRheaConfig struct{}

var FfiConverterRheaConfigINSTANCE = FfiConverterRheaConfig{}

func (c FfiConverterRheaConfig) Lift(rb RustBufferI) RheaConfig {
	return LiftFromRustBuffer[RheaConfig](c, rb)
}

func (c FfiConverterRheaConfig) Read(reader io.Reader) RheaConfig {
	return RheaConfig{
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterSequenceRheaEndpointINSTANCE.Read(reader),
		FfiConverterOptionalStringINSTANCE.Read(reader),
		FfiConverterOptionalStringINSTANCE.Read(reader),
		FfiConverterOptionalStringINSTANCE.Read(reader),
		FfiConverterOptionalStringINSTANCE.Read(reader),
		FfiConverterOptionalStringINSTANCE.Read(reader),
		FfiConverterOptionalStringINSTANCE.Read(reader),
		FfiConverterOptionalStringINSTANCE.Read(reader),
		FfiConverterOptionalStringINSTANCE.Read(reader),
		FfiConverterOptionalStringINSTANCE.Read(reader),
		FfiConverterOptionalBytesINSTANCE.Read(reader),
		FfiConverterOptionalBoolINSTANCE.Read(reader),
		FfiConverterOptionalUint64INSTANCE.Read(reader),
		FfiConverterOptionalUint64INSTANCE.Read(reader),
		FfiConverterOptionalUint64INSTANCE.Read(reader),
		FfiConverterOptionalUint64INSTANCE.Read(reader),
		FfiConverterOptionalUint32INSTANCE.Read(reader),
		FfiConverterOptionalUint32INSTANCE.Read(reader),
		FfiConverterOptionalUint32INSTANCE.Read(reader),
		FfiConverterOptionalUint32INSTANCE.Read(reader),
	}
}

func (c FfiConverterRheaConfig) Lower(value RheaConfig) C.RustBuffer {
	return LowerIntoRustBuffer[RheaConfig](c, value)
}

func (c FfiConverterRheaConfig) LowerExternal(value RheaConfig) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[RheaConfig](c, value))
}

func (c FfiConverterRheaConfig) Write(writer io.Writer, value RheaConfig) {
	FfiConverterStringINSTANCE.Write(writer, value.Addr)
	FfiConverterStringINSTANCE.Write(writer, value.ServerPubkeyHex)
	FfiConverterSequenceRheaEndpointINSTANCE.Write(writer, value.ExtraEndpoints)
	FfiConverterOptionalStringINSTANCE.Write(writer, value.CaPem)
	FfiConverterOptionalStringINSTANCE.Write(writer, value.CaPemFile)
	FfiConverterOptionalStringINSTANCE.Write(writer, value.ServerName)
	FfiConverterOptionalStringINSTANCE.Write(writer, value.IdentityPem)
	FfiConverterOptionalStringINSTANCE.Write(writer, value.IdentityPemFile)
	FfiConverterOptionalStringINSTANCE.Write(writer, value.MtlsCertPem)
	FfiConverterOptionalStringINSTANCE.Write(writer, value.MtlsKeyPem)
	FfiConverterOptionalStringINSTANCE.Write(writer, value.MtlsCertFile)
	FfiConverterOptionalStringINSTANCE.Write(writer, value.MtlsKeyFile)
	FfiConverterOptionalBytesINSTANCE.Write(writer, value.SharedSecret)
	FfiConverterOptionalBoolINSTANCE.Write(writer, value.TcpNodelay)
	FfiConverterOptionalUint64INSTANCE.Write(writer, value.ConnectTimeoutMs)
	FfiConverterOptionalUint64INSTANCE.Write(writer, value.HandshakeTimeoutMs)
	FfiConverterOptionalUint64INSTANCE.Write(writer, value.OperationTimeoutMs)
	FfiConverterOptionalUint64INSTANCE.Write(writer, value.HeartbeatIntervalMs)
	FfiConverterOptionalUint32INSTANCE.Write(writer, value.MinConnections)
	FfiConverterOptionalUint32INSTANCE.Write(writer, value.MaxConnections)
	FfiConverterOptionalUint32INSTANCE.Write(writer, value.MaxFramePayload)
	FfiConverterOptionalUint32INSTANCE.Write(writer, value.MaxRetries)
}

type FfiDestroyerRheaConfig struct{}

func (_ FfiDestroyerRheaConfig) Destroy(value RheaConfig) {
	value.Destroy()
}

type RheaDamagedChunkInfo struct {
	Digest string
	Reason string
}

func (r *RheaDamagedChunkInfo) Destroy() {
	FfiDestroyerString{}.Destroy(r.Digest)
	FfiDestroyerString{}.Destroy(r.Reason)
}

type FfiConverterRheaDamagedChunkInfo struct{}

var FfiConverterRheaDamagedChunkInfoINSTANCE = FfiConverterRheaDamagedChunkInfo{}

func (c FfiConverterRheaDamagedChunkInfo) Lift(rb RustBufferI) RheaDamagedChunkInfo {
	return LiftFromRustBuffer[RheaDamagedChunkInfo](c, rb)
}

func (c FfiConverterRheaDamagedChunkInfo) Read(reader io.Reader) RheaDamagedChunkInfo {
	return RheaDamagedChunkInfo{
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterStringINSTANCE.Read(reader),
	}
}

func (c FfiConverterRheaDamagedChunkInfo) Lower(value RheaDamagedChunkInfo) C.RustBuffer {
	return LowerIntoRustBuffer[RheaDamagedChunkInfo](c, value)
}

func (c FfiConverterRheaDamagedChunkInfo) LowerExternal(value RheaDamagedChunkInfo) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[RheaDamagedChunkInfo](c, value))
}

func (c FfiConverterRheaDamagedChunkInfo) Write(writer io.Writer, value RheaDamagedChunkInfo) {
	FfiConverterStringINSTANCE.Write(writer, value.Digest)
	FfiConverterStringINSTANCE.Write(writer, value.Reason)
}

type FfiDestroyerRheaDamagedChunkInfo struct{}

func (_ FfiDestroyerRheaDamagedChunkInfo) Destroy(value RheaDamagedChunkInfo) {
	value.Destroy()
}

type RheaDownloadBytesResult struct {
	Data   []byte
	Report RheaDownloadReport
}

func (r *RheaDownloadBytesResult) Destroy() {
	FfiDestroyerBytes{}.Destroy(r.Data)
	FfiDestroyerRheaDownloadReport{}.Destroy(r.Report)
}

type FfiConverterRheaDownloadBytesResult struct{}

var FfiConverterRheaDownloadBytesResultINSTANCE = FfiConverterRheaDownloadBytesResult{}

func (c FfiConverterRheaDownloadBytesResult) Lift(rb RustBufferI) RheaDownloadBytesResult {
	return LiftFromRustBuffer[RheaDownloadBytesResult](c, rb)
}

func (c FfiConverterRheaDownloadBytesResult) Read(reader io.Reader) RheaDownloadBytesResult {
	return RheaDownloadBytesResult{
		FfiConverterBytesINSTANCE.Read(reader),
		FfiConverterRheaDownloadReportINSTANCE.Read(reader),
	}
}

func (c FfiConverterRheaDownloadBytesResult) Lower(value RheaDownloadBytesResult) C.RustBuffer {
	return LowerIntoRustBuffer[RheaDownloadBytesResult](c, value)
}

func (c FfiConverterRheaDownloadBytesResult) LowerExternal(value RheaDownloadBytesResult) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[RheaDownloadBytesResult](c, value))
}

func (c FfiConverterRheaDownloadBytesResult) Write(writer io.Writer, value RheaDownloadBytesResult) {
	FfiConverterBytesINSTANCE.Write(writer, value.Data)
	FfiConverterRheaDownloadReportINSTANCE.Write(writer, value.Report)
}

type FfiDestroyerRheaDownloadBytesResult struct{}

func (_ FfiDestroyerRheaDownloadBytesResult) Destroy(value RheaDownloadBytesResult) {
	value.Destroy()
}

type RheaDownloadOptions struct {
	ExpectedContentBlake3Hex  *string
	ExpectedManifestBlake3Hex *string
}

func (r *RheaDownloadOptions) Destroy() {
	FfiDestroyerOptionalString{}.Destroy(r.ExpectedContentBlake3Hex)
	FfiDestroyerOptionalString{}.Destroy(r.ExpectedManifestBlake3Hex)
}

type FfiConverterRheaDownloadOptions struct{}

var FfiConverterRheaDownloadOptionsINSTANCE = FfiConverterRheaDownloadOptions{}

func (c FfiConverterRheaDownloadOptions) Lift(rb RustBufferI) RheaDownloadOptions {
	return LiftFromRustBuffer[RheaDownloadOptions](c, rb)
}

func (c FfiConverterRheaDownloadOptions) Read(reader io.Reader) RheaDownloadOptions {
	return RheaDownloadOptions{
		FfiConverterOptionalStringINSTANCE.Read(reader),
		FfiConverterOptionalStringINSTANCE.Read(reader),
	}
}

func (c FfiConverterRheaDownloadOptions) Lower(value RheaDownloadOptions) C.RustBuffer {
	return LowerIntoRustBuffer[RheaDownloadOptions](c, value)
}

func (c FfiConverterRheaDownloadOptions) LowerExternal(value RheaDownloadOptions) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[RheaDownloadOptions](c, value))
}

func (c FfiConverterRheaDownloadOptions) Write(writer io.Writer, value RheaDownloadOptions) {
	FfiConverterOptionalStringINSTANCE.Write(writer, value.ExpectedContentBlake3Hex)
	FfiConverterOptionalStringINSTANCE.Write(writer, value.ExpectedManifestBlake3Hex)
}

type FfiDestroyerRheaDownloadOptions struct{}

func (_ FfiDestroyerRheaDownloadOptions) Destroy(value RheaDownloadOptions) {
	value.Destroy()
}

type RheaDownloadReport struct {
	ArtifactId        string
	Version           uint64
	MediaType         string
	TotalBytes        uint64
	ChunkCount        uint64
	ManifestBlake3Hex string
	ContentBlake3Hex  string
}

func (r *RheaDownloadReport) Destroy() {
	FfiDestroyerString{}.Destroy(r.ArtifactId)
	FfiDestroyerUint64{}.Destroy(r.Version)
	FfiDestroyerString{}.Destroy(r.MediaType)
	FfiDestroyerUint64{}.Destroy(r.TotalBytes)
	FfiDestroyerUint64{}.Destroy(r.ChunkCount)
	FfiDestroyerString{}.Destroy(r.ManifestBlake3Hex)
	FfiDestroyerString{}.Destroy(r.ContentBlake3Hex)
}

type FfiConverterRheaDownloadReport struct{}

var FfiConverterRheaDownloadReportINSTANCE = FfiConverterRheaDownloadReport{}

func (c FfiConverterRheaDownloadReport) Lift(rb RustBufferI) RheaDownloadReport {
	return LiftFromRustBuffer[RheaDownloadReport](c, rb)
}

func (c FfiConverterRheaDownloadReport) Read(reader io.Reader) RheaDownloadReport {
	return RheaDownloadReport{
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterStringINSTANCE.Read(reader),
	}
}

func (c FfiConverterRheaDownloadReport) Lower(value RheaDownloadReport) C.RustBuffer {
	return LowerIntoRustBuffer[RheaDownloadReport](c, value)
}

func (c FfiConverterRheaDownloadReport) LowerExternal(value RheaDownloadReport) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[RheaDownloadReport](c, value))
}

func (c FfiConverterRheaDownloadReport) Write(writer io.Writer, value RheaDownloadReport) {
	FfiConverterStringINSTANCE.Write(writer, value.ArtifactId)
	FfiConverterUint64INSTANCE.Write(writer, value.Version)
	FfiConverterStringINSTANCE.Write(writer, value.MediaType)
	FfiConverterUint64INSTANCE.Write(writer, value.TotalBytes)
	FfiConverterUint64INSTANCE.Write(writer, value.ChunkCount)
	FfiConverterStringINSTANCE.Write(writer, value.ManifestBlake3Hex)
	FfiConverterStringINSTANCE.Write(writer, value.ContentBlake3Hex)
}

type FfiDestroyerRheaDownloadReport struct{}

func (_ FfiDestroyerRheaDownloadReport) Destroy(value RheaDownloadReport) {
	value.Destroy()
}

type RheaEndpoint struct {
	Addr            string
	ServerPubkeyHex string
	ServerName      *string
}

func (r *RheaEndpoint) Destroy() {
	FfiDestroyerString{}.Destroy(r.Addr)
	FfiDestroyerString{}.Destroy(r.ServerPubkeyHex)
	FfiDestroyerOptionalString{}.Destroy(r.ServerName)
}

type FfiConverterRheaEndpoint struct{}

var FfiConverterRheaEndpointINSTANCE = FfiConverterRheaEndpoint{}

func (c FfiConverterRheaEndpoint) Lift(rb RustBufferI) RheaEndpoint {
	return LiftFromRustBuffer[RheaEndpoint](c, rb)
}

func (c FfiConverterRheaEndpoint) Read(reader io.Reader) RheaEndpoint {
	return RheaEndpoint{
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterOptionalStringINSTANCE.Read(reader),
	}
}

func (c FfiConverterRheaEndpoint) Lower(value RheaEndpoint) C.RustBuffer {
	return LowerIntoRustBuffer[RheaEndpoint](c, value)
}

func (c FfiConverterRheaEndpoint) LowerExternal(value RheaEndpoint) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[RheaEndpoint](c, value))
}

func (c FfiConverterRheaEndpoint) Write(writer io.Writer, value RheaEndpoint) {
	FfiConverterStringINSTANCE.Write(writer, value.Addr)
	FfiConverterStringINSTANCE.Write(writer, value.ServerPubkeyHex)
	FfiConverterOptionalStringINSTANCE.Write(writer, value.ServerName)
}

type FfiDestroyerRheaEndpoint struct{}

func (_ FfiDestroyerRheaEndpoint) Destroy(value RheaEndpoint) {
	value.Destroy()
}

type RheaErrorLocation struct {
	Line    uint32
	Column  uint32
	Length  uint32
	Snippet *string
}

func (r *RheaErrorLocation) Destroy() {
	FfiDestroyerUint32{}.Destroy(r.Line)
	FfiDestroyerUint32{}.Destroy(r.Column)
	FfiDestroyerUint32{}.Destroy(r.Length)
	FfiDestroyerOptionalString{}.Destroy(r.Snippet)
}

type FfiConverterRheaErrorLocation struct{}

var FfiConverterRheaErrorLocationINSTANCE = FfiConverterRheaErrorLocation{}

func (c FfiConverterRheaErrorLocation) Lift(rb RustBufferI) RheaErrorLocation {
	return LiftFromRustBuffer[RheaErrorLocation](c, rb)
}

func (c FfiConverterRheaErrorLocation) Read(reader io.Reader) RheaErrorLocation {
	return RheaErrorLocation{
		FfiConverterUint32INSTANCE.Read(reader),
		FfiConverterUint32INSTANCE.Read(reader),
		FfiConverterUint32INSTANCE.Read(reader),
		FfiConverterOptionalStringINSTANCE.Read(reader),
	}
}

func (c FfiConverterRheaErrorLocation) Lower(value RheaErrorLocation) C.RustBuffer {
	return LowerIntoRustBuffer[RheaErrorLocation](c, value)
}

func (c FfiConverterRheaErrorLocation) LowerExternal(value RheaErrorLocation) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[RheaErrorLocation](c, value))
}

func (c FfiConverterRheaErrorLocation) Write(writer io.Writer, value RheaErrorLocation) {
	FfiConverterUint32INSTANCE.Write(writer, value.Line)
	FfiConverterUint32INSTANCE.Write(writer, value.Column)
	FfiConverterUint32INSTANCE.Write(writer, value.Length)
	FfiConverterOptionalStringINSTANCE.Write(writer, value.Snippet)
}

type FfiDestroyerRheaErrorLocation struct{}

func (_ FfiDestroyerRheaErrorLocation) Destroy(value RheaErrorLocation) {
	value.Destroy()
}

type RheaFindPage struct {
	RowsJson []string
	Examined uint64
	Next     *string
}

func (r *RheaFindPage) Destroy() {
	FfiDestroyerSequenceString{}.Destroy(r.RowsJson)
	FfiDestroyerUint64{}.Destroy(r.Examined)
	FfiDestroyerOptionalString{}.Destroy(r.Next)
}

type FfiConverterRheaFindPage struct{}

var FfiConverterRheaFindPageINSTANCE = FfiConverterRheaFindPage{}

func (c FfiConverterRheaFindPage) Lift(rb RustBufferI) RheaFindPage {
	return LiftFromRustBuffer[RheaFindPage](c, rb)
}

func (c FfiConverterRheaFindPage) Read(reader io.Reader) RheaFindPage {
	return RheaFindPage{
		FfiConverterSequenceStringINSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterOptionalStringINSTANCE.Read(reader),
	}
}

func (c FfiConverterRheaFindPage) Lower(value RheaFindPage) C.RustBuffer {
	return LowerIntoRustBuffer[RheaFindPage](c, value)
}

func (c FfiConverterRheaFindPage) LowerExternal(value RheaFindPage) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[RheaFindPage](c, value))
}

func (c FfiConverterRheaFindPage) Write(writer io.Writer, value RheaFindPage) {
	FfiConverterSequenceStringINSTANCE.Write(writer, value.RowsJson)
	FfiConverterUint64INSTANCE.Write(writer, value.Examined)
	FfiConverterOptionalStringINSTANCE.Write(writer, value.Next)
}

type FfiDestroyerRheaFindPage struct{}

func (_ FfiDestroyerRheaFindPage) Destroy(value RheaFindPage) {
	value.Destroy()
}

type RheaGcSweepReport struct {
	LiveDigests     uint64
	ReclaimedChunks uint64
	ReclaimedBytes  uint64
	DryRun          bool
}

func (r *RheaGcSweepReport) Destroy() {
	FfiDestroyerUint64{}.Destroy(r.LiveDigests)
	FfiDestroyerUint64{}.Destroy(r.ReclaimedChunks)
	FfiDestroyerUint64{}.Destroy(r.ReclaimedBytes)
	FfiDestroyerBool{}.Destroy(r.DryRun)
}

type FfiConverterRheaGcSweepReport struct{}

var FfiConverterRheaGcSweepReportINSTANCE = FfiConverterRheaGcSweepReport{}

func (c FfiConverterRheaGcSweepReport) Lift(rb RustBufferI) RheaGcSweepReport {
	return LiftFromRustBuffer[RheaGcSweepReport](c, rb)
}

func (c FfiConverterRheaGcSweepReport) Read(reader io.Reader) RheaGcSweepReport {
	return RheaGcSweepReport{
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterBoolINSTANCE.Read(reader),
	}
}

func (c FfiConverterRheaGcSweepReport) Lower(value RheaGcSweepReport) C.RustBuffer {
	return LowerIntoRustBuffer[RheaGcSweepReport](c, value)
}

func (c FfiConverterRheaGcSweepReport) LowerExternal(value RheaGcSweepReport) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[RheaGcSweepReport](c, value))
}

func (c FfiConverterRheaGcSweepReport) Write(writer io.Writer, value RheaGcSweepReport) {
	FfiConverterUint64INSTANCE.Write(writer, value.LiveDigests)
	FfiConverterUint64INSTANCE.Write(writer, value.ReclaimedChunks)
	FfiConverterUint64INSTANCE.Write(writer, value.ReclaimedBytes)
	FfiConverterBoolINSTANCE.Write(writer, value.DryRun)
}

type FfiDestroyerRheaGcSweepReport struct{}

func (_ FfiDestroyerRheaGcSweepReport) Destroy(value RheaGcSweepReport) {
	value.Destroy()
}

type RheaManifestInfo struct {
	ArtifactId        string
	Version           uint64
	MediaType         string
	CreatedAtMs       uint64
	TotalBytes        uint64
	ManifestBlake3Hex string
	ChunkDigestsHex   []string
}

func (r *RheaManifestInfo) Destroy() {
	FfiDestroyerString{}.Destroy(r.ArtifactId)
	FfiDestroyerUint64{}.Destroy(r.Version)
	FfiDestroyerString{}.Destroy(r.MediaType)
	FfiDestroyerUint64{}.Destroy(r.CreatedAtMs)
	FfiDestroyerUint64{}.Destroy(r.TotalBytes)
	FfiDestroyerString{}.Destroy(r.ManifestBlake3Hex)
	FfiDestroyerSequenceString{}.Destroy(r.ChunkDigestsHex)
}

type FfiConverterRheaManifestInfo struct{}

var FfiConverterRheaManifestInfoINSTANCE = FfiConverterRheaManifestInfo{}

func (c FfiConverterRheaManifestInfo) Lift(rb RustBufferI) RheaManifestInfo {
	return LiftFromRustBuffer[RheaManifestInfo](c, rb)
}

func (c FfiConverterRheaManifestInfo) Read(reader io.Reader) RheaManifestInfo {
	return RheaManifestInfo{
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterSequenceStringINSTANCE.Read(reader),
	}
}

func (c FfiConverterRheaManifestInfo) Lower(value RheaManifestInfo) C.RustBuffer {
	return LowerIntoRustBuffer[RheaManifestInfo](c, value)
}

func (c FfiConverterRheaManifestInfo) LowerExternal(value RheaManifestInfo) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[RheaManifestInfo](c, value))
}

func (c FfiConverterRheaManifestInfo) Write(writer io.Writer, value RheaManifestInfo) {
	FfiConverterStringINSTANCE.Write(writer, value.ArtifactId)
	FfiConverterUint64INSTANCE.Write(writer, value.Version)
	FfiConverterStringINSTANCE.Write(writer, value.MediaType)
	FfiConverterUint64INSTANCE.Write(writer, value.CreatedAtMs)
	FfiConverterUint64INSTANCE.Write(writer, value.TotalBytes)
	FfiConverterStringINSTANCE.Write(writer, value.ManifestBlake3Hex)
	FfiConverterSequenceStringINSTANCE.Write(writer, value.ChunkDigestsHex)
}

type FfiDestroyerRheaManifestInfo struct{}

func (_ FfiDestroyerRheaManifestInfo) Destroy(value RheaManifestInfo) {
	value.Destroy()
}

type RheaPoolHealth struct {
	Name                 string
	QueueCapacity        uint64
	InFlight             uint64
	CompletedOps         uint64
	RejectedBackpressure uint64
	PanicsCaught         uint64
}

func (r *RheaPoolHealth) Destroy() {
	FfiDestroyerString{}.Destroy(r.Name)
	FfiDestroyerUint64{}.Destroy(r.QueueCapacity)
	FfiDestroyerUint64{}.Destroy(r.InFlight)
	FfiDestroyerUint64{}.Destroy(r.CompletedOps)
	FfiDestroyerUint64{}.Destroy(r.RejectedBackpressure)
	FfiDestroyerUint64{}.Destroy(r.PanicsCaught)
}

type FfiConverterRheaPoolHealth struct{}

var FfiConverterRheaPoolHealthINSTANCE = FfiConverterRheaPoolHealth{}

func (c FfiConverterRheaPoolHealth) Lift(rb RustBufferI) RheaPoolHealth {
	return LiftFromRustBuffer[RheaPoolHealth](c, rb)
}

func (c FfiConverterRheaPoolHealth) Read(reader io.Reader) RheaPoolHealth {
	return RheaPoolHealth{
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
	}
}

func (c FfiConverterRheaPoolHealth) Lower(value RheaPoolHealth) C.RustBuffer {
	return LowerIntoRustBuffer[RheaPoolHealth](c, value)
}

func (c FfiConverterRheaPoolHealth) LowerExternal(value RheaPoolHealth) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[RheaPoolHealth](c, value))
}

func (c FfiConverterRheaPoolHealth) Write(writer io.Writer, value RheaPoolHealth) {
	FfiConverterStringINSTANCE.Write(writer, value.Name)
	FfiConverterUint64INSTANCE.Write(writer, value.QueueCapacity)
	FfiConverterUint64INSTANCE.Write(writer, value.InFlight)
	FfiConverterUint64INSTANCE.Write(writer, value.CompletedOps)
	FfiConverterUint64INSTANCE.Write(writer, value.RejectedBackpressure)
	FfiConverterUint64INSTANCE.Write(writer, value.PanicsCaught)
}

type FfiDestroyerRheaPoolHealth struct{}

func (_ FfiDestroyerRheaPoolHealth) Destroy(value RheaPoolHealth) {
	value.Destroy()
}

type RheaPoolStats struct {
	LiveConnections uint64
	IdleConnections uint64
	MinConnections  uint64
	MaxConnections  uint64
}

func (r *RheaPoolStats) Destroy() {
	FfiDestroyerUint64{}.Destroy(r.LiveConnections)
	FfiDestroyerUint64{}.Destroy(r.IdleConnections)
	FfiDestroyerUint64{}.Destroy(r.MinConnections)
	FfiDestroyerUint64{}.Destroy(r.MaxConnections)
}

type FfiConverterRheaPoolStats struct{}

var FfiConverterRheaPoolStatsINSTANCE = FfiConverterRheaPoolStats{}

func (c FfiConverterRheaPoolStats) Lift(rb RustBufferI) RheaPoolStats {
	return LiftFromRustBuffer[RheaPoolStats](c, rb)
}

func (c FfiConverterRheaPoolStats) Read(reader io.Reader) RheaPoolStats {
	return RheaPoolStats{
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
	}
}

func (c FfiConverterRheaPoolStats) Lower(value RheaPoolStats) C.RustBuffer {
	return LowerIntoRustBuffer[RheaPoolStats](c, value)
}

func (c FfiConverterRheaPoolStats) LowerExternal(value RheaPoolStats) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[RheaPoolStats](c, value))
}

func (c FfiConverterRheaPoolStats) Write(writer io.Writer, value RheaPoolStats) {
	FfiConverterUint64INSTANCE.Write(writer, value.LiveConnections)
	FfiConverterUint64INSTANCE.Write(writer, value.IdleConnections)
	FfiConverterUint64INSTANCE.Write(writer, value.MinConnections)
	FfiConverterUint64INSTANCE.Write(writer, value.MaxConnections)
}

type FfiDestroyerRheaPoolStats struct{}

func (_ FfiDestroyerRheaPoolStats) Destroy(value RheaPoolStats) {
	value.Destroy()
}

type RheaReadOnlyPartInfo struct {
	Part   string
	Reason string
}

func (r *RheaReadOnlyPartInfo) Destroy() {
	FfiDestroyerString{}.Destroy(r.Part)
	FfiDestroyerString{}.Destroy(r.Reason)
}

type FfiConverterRheaReadOnlyPartInfo struct{}

var FfiConverterRheaReadOnlyPartInfoINSTANCE = FfiConverterRheaReadOnlyPartInfo{}

func (c FfiConverterRheaReadOnlyPartInfo) Lift(rb RustBufferI) RheaReadOnlyPartInfo {
	return LiftFromRustBuffer[RheaReadOnlyPartInfo](c, rb)
}

func (c FfiConverterRheaReadOnlyPartInfo) Read(reader io.Reader) RheaReadOnlyPartInfo {
	return RheaReadOnlyPartInfo{
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterStringINSTANCE.Read(reader),
	}
}

func (c FfiConverterRheaReadOnlyPartInfo) Lower(value RheaReadOnlyPartInfo) C.RustBuffer {
	return LowerIntoRustBuffer[RheaReadOnlyPartInfo](c, value)
}

func (c FfiConverterRheaReadOnlyPartInfo) LowerExternal(value RheaReadOnlyPartInfo) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[RheaReadOnlyPartInfo](c, value))
}

func (c FfiConverterRheaReadOnlyPartInfo) Write(writer io.Writer, value RheaReadOnlyPartInfo) {
	FfiConverterStringINSTANCE.Write(writer, value.Part)
	FfiConverterStringINSTANCE.Write(writer, value.Reason)
}

type FfiDestroyerRheaReadOnlyPartInfo struct{}

func (_ FfiDestroyerRheaReadOnlyPartInfo) Destroy(value RheaReadOnlyPartInfo) {
	value.Destroy()
}

type RheaReplicaHealth struct {
	Id              string
	ConfirmedCommit uint64
	SeenMsAgo       uint64
}

func (r *RheaReplicaHealth) Destroy() {
	FfiDestroyerString{}.Destroy(r.Id)
	FfiDestroyerUint64{}.Destroy(r.ConfirmedCommit)
	FfiDestroyerUint64{}.Destroy(r.SeenMsAgo)
}

type FfiConverterRheaReplicaHealth struct{}

var FfiConverterRheaReplicaHealthINSTANCE = FfiConverterRheaReplicaHealth{}

func (c FfiConverterRheaReplicaHealth) Lift(rb RustBufferI) RheaReplicaHealth {
	return LiftFromRustBuffer[RheaReplicaHealth](c, rb)
}

func (c FfiConverterRheaReplicaHealth) Read(reader io.Reader) RheaReplicaHealth {
	return RheaReplicaHealth{
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
	}
}

func (c FfiConverterRheaReplicaHealth) Lower(value RheaReplicaHealth) C.RustBuffer {
	return LowerIntoRustBuffer[RheaReplicaHealth](c, value)
}

func (c FfiConverterRheaReplicaHealth) LowerExternal(value RheaReplicaHealth) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[RheaReplicaHealth](c, value))
}

func (c FfiConverterRheaReplicaHealth) Write(writer io.Writer, value RheaReplicaHealth) {
	FfiConverterStringINSTANCE.Write(writer, value.Id)
	FfiConverterUint64INSTANCE.Write(writer, value.ConfirmedCommit)
	FfiConverterUint64INSTANCE.Write(writer, value.SeenMsAgo)
}

type FfiDestroyerRheaReplicaHealth struct{}

func (_ FfiDestroyerRheaReplicaHealth) Destroy(value RheaReplicaHealth) {
	value.Destroy()
}

type RheaReplicationHealth struct {
	Role          string
	Epoch         uint64
	Peer          string
	Synchronous   bool
	Connected     bool
	Copying       bool
	CommitsBehind uint64
	LastError     *string
	Copies        uint64
	Repairs       uint64
	Replicas      []RheaReplicaHealth
}

func (r *RheaReplicationHealth) Destroy() {
	FfiDestroyerString{}.Destroy(r.Role)
	FfiDestroyerUint64{}.Destroy(r.Epoch)
	FfiDestroyerString{}.Destroy(r.Peer)
	FfiDestroyerBool{}.Destroy(r.Synchronous)
	FfiDestroyerBool{}.Destroy(r.Connected)
	FfiDestroyerBool{}.Destroy(r.Copying)
	FfiDestroyerUint64{}.Destroy(r.CommitsBehind)
	FfiDestroyerOptionalString{}.Destroy(r.LastError)
	FfiDestroyerUint64{}.Destroy(r.Copies)
	FfiDestroyerUint64{}.Destroy(r.Repairs)
	FfiDestroyerSequenceRheaReplicaHealth{}.Destroy(r.Replicas)
}

type FfiConverterRheaReplicationHealth struct{}

var FfiConverterRheaReplicationHealthINSTANCE = FfiConverterRheaReplicationHealth{}

func (c FfiConverterRheaReplicationHealth) Lift(rb RustBufferI) RheaReplicationHealth {
	return LiftFromRustBuffer[RheaReplicationHealth](c, rb)
}

func (c FfiConverterRheaReplicationHealth) Read(reader io.Reader) RheaReplicationHealth {
	return RheaReplicationHealth{
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterBoolINSTANCE.Read(reader),
		FfiConverterBoolINSTANCE.Read(reader),
		FfiConverterBoolINSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterOptionalStringINSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterSequenceRheaReplicaHealthINSTANCE.Read(reader),
	}
}

func (c FfiConverterRheaReplicationHealth) Lower(value RheaReplicationHealth) C.RustBuffer {
	return LowerIntoRustBuffer[RheaReplicationHealth](c, value)
}

func (c FfiConverterRheaReplicationHealth) LowerExternal(value RheaReplicationHealth) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[RheaReplicationHealth](c, value))
}

func (c FfiConverterRheaReplicationHealth) Write(writer io.Writer, value RheaReplicationHealth) {
	FfiConverterStringINSTANCE.Write(writer, value.Role)
	FfiConverterUint64INSTANCE.Write(writer, value.Epoch)
	FfiConverterStringINSTANCE.Write(writer, value.Peer)
	FfiConverterBoolINSTANCE.Write(writer, value.Synchronous)
	FfiConverterBoolINSTANCE.Write(writer, value.Connected)
	FfiConverterBoolINSTANCE.Write(writer, value.Copying)
	FfiConverterUint64INSTANCE.Write(writer, value.CommitsBehind)
	FfiConverterOptionalStringINSTANCE.Write(writer, value.LastError)
	FfiConverterUint64INSTANCE.Write(writer, value.Copies)
	FfiConverterUint64INSTANCE.Write(writer, value.Repairs)
	FfiConverterSequenceRheaReplicaHealthINSTANCE.Write(writer, value.Replicas)
}

type FfiDestroyerRheaReplicationHealth struct{}

func (_ FfiDestroyerRheaReplicationHealth) Destroy(value RheaReplicationHealth) {
	value.Destroy()
}

type RheaServerHealth struct {
	Pools       []RheaPoolHealth
	Store       RheaStoreHealth
	Replication *RheaReplicationHealth
}

func (r *RheaServerHealth) Destroy() {
	FfiDestroyerSequenceRheaPoolHealth{}.Destroy(r.Pools)
	FfiDestroyerRheaStoreHealth{}.Destroy(r.Store)
	FfiDestroyerOptionalRheaReplicationHealth{}.Destroy(r.Replication)
}

type FfiConverterRheaServerHealth struct{}

var FfiConverterRheaServerHealthINSTANCE = FfiConverterRheaServerHealth{}

func (c FfiConverterRheaServerHealth) Lift(rb RustBufferI) RheaServerHealth {
	return LiftFromRustBuffer[RheaServerHealth](c, rb)
}

func (c FfiConverterRheaServerHealth) Read(reader io.Reader) RheaServerHealth {
	return RheaServerHealth{
		FfiConverterSequenceRheaPoolHealthINSTANCE.Read(reader),
		FfiConverterRheaStoreHealthINSTANCE.Read(reader),
		FfiConverterOptionalRheaReplicationHealthINSTANCE.Read(reader),
	}
}

func (c FfiConverterRheaServerHealth) Lower(value RheaServerHealth) C.RustBuffer {
	return LowerIntoRustBuffer[RheaServerHealth](c, value)
}

func (c FfiConverterRheaServerHealth) LowerExternal(value RheaServerHealth) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[RheaServerHealth](c, value))
}

func (c FfiConverterRheaServerHealth) Write(writer io.Writer, value RheaServerHealth) {
	FfiConverterSequenceRheaPoolHealthINSTANCE.Write(writer, value.Pools)
	FfiConverterRheaStoreHealthINSTANCE.Write(writer, value.Store)
	FfiConverterOptionalRheaReplicationHealthINSTANCE.Write(writer, value.Replication)
}

type FfiDestroyerRheaServerHealth struct{}

func (_ FfiDestroyerRheaServerHealth) Destroy(value RheaServerHealth) {
	value.Destroy()
}

type RheaStepResult struct {
	StepIndex  uint32
	Op         string
	DurationUs uint64
	ResultJson string
}

func (r *RheaStepResult) Destroy() {
	FfiDestroyerUint32{}.Destroy(r.StepIndex)
	FfiDestroyerString{}.Destroy(r.Op)
	FfiDestroyerUint64{}.Destroy(r.DurationUs)
	FfiDestroyerString{}.Destroy(r.ResultJson)
}

type FfiConverterRheaStepResult struct{}

var FfiConverterRheaStepResultINSTANCE = FfiConverterRheaStepResult{}

func (c FfiConverterRheaStepResult) Lift(rb RustBufferI) RheaStepResult {
	return LiftFromRustBuffer[RheaStepResult](c, rb)
}

func (c FfiConverterRheaStepResult) Read(reader io.Reader) RheaStepResult {
	return RheaStepResult{
		FfiConverterUint32INSTANCE.Read(reader),
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterStringINSTANCE.Read(reader),
	}
}

func (c FfiConverterRheaStepResult) Lower(value RheaStepResult) C.RustBuffer {
	return LowerIntoRustBuffer[RheaStepResult](c, value)
}

func (c FfiConverterRheaStepResult) LowerExternal(value RheaStepResult) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[RheaStepResult](c, value))
}

func (c FfiConverterRheaStepResult) Write(writer io.Writer, value RheaStepResult) {
	FfiConverterUint32INSTANCE.Write(writer, value.StepIndex)
	FfiConverterStringINSTANCE.Write(writer, value.Op)
	FfiConverterUint64INSTANCE.Write(writer, value.DurationUs)
	FfiConverterStringINSTANCE.Write(writer, value.ResultJson)
}

type FfiDestroyerRheaStepResult struct{}

func (_ FfiDestroyerRheaStepResult) Destroy(value RheaStepResult) {
	value.Destroy()
}

type RheaStoreHealth struct {
	ChunkCount        uint64
	ChunkBytes        uint64
	Segments          uint64
	SegmentBytes      uint64
	GarbageBytes      uint64
	OpenFiles         uint64
	ManifestCount     uint64
	DeletedVersions   uint64
	PinCount          uint64
	ActiveStreams     uint64
	LastCommit        uint64
	LogBytes          uint64
	Checkpoints       uint64
	DamagedChunks     []RheaDamagedChunkInfo
	DamagedChunkCount uint64
	LogRecordsDamaged uint64
	LostIndexEntries  uint64
	ReadOnly          []RheaReadOnlyPartInfo
}

func (r *RheaStoreHealth) Destroy() {
	FfiDestroyerUint64{}.Destroy(r.ChunkCount)
	FfiDestroyerUint64{}.Destroy(r.ChunkBytes)
	FfiDestroyerUint64{}.Destroy(r.Segments)
	FfiDestroyerUint64{}.Destroy(r.SegmentBytes)
	FfiDestroyerUint64{}.Destroy(r.GarbageBytes)
	FfiDestroyerUint64{}.Destroy(r.OpenFiles)
	FfiDestroyerUint64{}.Destroy(r.ManifestCount)
	FfiDestroyerUint64{}.Destroy(r.DeletedVersions)
	FfiDestroyerUint64{}.Destroy(r.PinCount)
	FfiDestroyerUint64{}.Destroy(r.ActiveStreams)
	FfiDestroyerUint64{}.Destroy(r.LastCommit)
	FfiDestroyerUint64{}.Destroy(r.LogBytes)
	FfiDestroyerUint64{}.Destroy(r.Checkpoints)
	FfiDestroyerSequenceRheaDamagedChunkInfo{}.Destroy(r.DamagedChunks)
	FfiDestroyerUint64{}.Destroy(r.DamagedChunkCount)
	FfiDestroyerUint64{}.Destroy(r.LogRecordsDamaged)
	FfiDestroyerUint64{}.Destroy(r.LostIndexEntries)
	FfiDestroyerSequenceRheaReadOnlyPartInfo{}.Destroy(r.ReadOnly)
}

type FfiConverterRheaStoreHealth struct{}

var FfiConverterRheaStoreHealthINSTANCE = FfiConverterRheaStoreHealth{}

func (c FfiConverterRheaStoreHealth) Lift(rb RustBufferI) RheaStoreHealth {
	return LiftFromRustBuffer[RheaStoreHealth](c, rb)
}

func (c FfiConverterRheaStoreHealth) Read(reader io.Reader) RheaStoreHealth {
	return RheaStoreHealth{
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterSequenceRheaDamagedChunkInfoINSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterSequenceRheaReadOnlyPartInfoINSTANCE.Read(reader),
	}
}

func (c FfiConverterRheaStoreHealth) Lower(value RheaStoreHealth) C.RustBuffer {
	return LowerIntoRustBuffer[RheaStoreHealth](c, value)
}

func (c FfiConverterRheaStoreHealth) LowerExternal(value RheaStoreHealth) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[RheaStoreHealth](c, value))
}

func (c FfiConverterRheaStoreHealth) Write(writer io.Writer, value RheaStoreHealth) {
	FfiConverterUint64INSTANCE.Write(writer, value.ChunkCount)
	FfiConverterUint64INSTANCE.Write(writer, value.ChunkBytes)
	FfiConverterUint64INSTANCE.Write(writer, value.Segments)
	FfiConverterUint64INSTANCE.Write(writer, value.SegmentBytes)
	FfiConverterUint64INSTANCE.Write(writer, value.GarbageBytes)
	FfiConverterUint64INSTANCE.Write(writer, value.OpenFiles)
	FfiConverterUint64INSTANCE.Write(writer, value.ManifestCount)
	FfiConverterUint64INSTANCE.Write(writer, value.DeletedVersions)
	FfiConverterUint64INSTANCE.Write(writer, value.PinCount)
	FfiConverterUint64INSTANCE.Write(writer, value.ActiveStreams)
	FfiConverterUint64INSTANCE.Write(writer, value.LastCommit)
	FfiConverterUint64INSTANCE.Write(writer, value.LogBytes)
	FfiConverterUint64INSTANCE.Write(writer, value.Checkpoints)
	FfiConverterSequenceRheaDamagedChunkInfoINSTANCE.Write(writer, value.DamagedChunks)
	FfiConverterUint64INSTANCE.Write(writer, value.DamagedChunkCount)
	FfiConverterUint64INSTANCE.Write(writer, value.LogRecordsDamaged)
	FfiConverterUint64INSTANCE.Write(writer, value.LostIndexEntries)
	FfiConverterSequenceRheaReadOnlyPartInfoINSTANCE.Write(writer, value.ReadOnly)
}

type FfiDestroyerRheaStoreHealth struct{}

func (_ FfiDestroyerRheaStoreHealth) Destroy(value RheaStoreHealth) {
	value.Destroy()
}

type RheaUploadOptions struct {
	ChunkSize                *uint32
	ExpectedContentBlake3Hex *string
}

func (r *RheaUploadOptions) Destroy() {
	FfiDestroyerOptionalUint32{}.Destroy(r.ChunkSize)
	FfiDestroyerOptionalString{}.Destroy(r.ExpectedContentBlake3Hex)
}

type FfiConverterRheaUploadOptions struct{}

var FfiConverterRheaUploadOptionsINSTANCE = FfiConverterRheaUploadOptions{}

func (c FfiConverterRheaUploadOptions) Lift(rb RustBufferI) RheaUploadOptions {
	return LiftFromRustBuffer[RheaUploadOptions](c, rb)
}

func (c FfiConverterRheaUploadOptions) Read(reader io.Reader) RheaUploadOptions {
	return RheaUploadOptions{
		FfiConverterOptionalUint32INSTANCE.Read(reader),
		FfiConverterOptionalStringINSTANCE.Read(reader),
	}
}

func (c FfiConverterRheaUploadOptions) Lower(value RheaUploadOptions) C.RustBuffer {
	return LowerIntoRustBuffer[RheaUploadOptions](c, value)
}

func (c FfiConverterRheaUploadOptions) LowerExternal(value RheaUploadOptions) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[RheaUploadOptions](c, value))
}

func (c FfiConverterRheaUploadOptions) Write(writer io.Writer, value RheaUploadOptions) {
	FfiConverterOptionalUint32INSTANCE.Write(writer, value.ChunkSize)
	FfiConverterOptionalStringINSTANCE.Write(writer, value.ExpectedContentBlake3Hex)
}

type FfiDestroyerRheaUploadOptions struct{}

func (_ FfiDestroyerRheaUploadOptions) Destroy(value RheaUploadOptions) {
	value.Destroy()
}

type RheaUploadReport struct {
	ArtifactId        string
	Version           uint64
	MediaType         string
	TotalBytes        uint64
	ChunkCount        uint32
	ManifestBlake3Hex string
	ContentBlake3Hex  string
}

func (r *RheaUploadReport) Destroy() {
	FfiDestroyerString{}.Destroy(r.ArtifactId)
	FfiDestroyerUint64{}.Destroy(r.Version)
	FfiDestroyerString{}.Destroy(r.MediaType)
	FfiDestroyerUint64{}.Destroy(r.TotalBytes)
	FfiDestroyerUint32{}.Destroy(r.ChunkCount)
	FfiDestroyerString{}.Destroy(r.ManifestBlake3Hex)
	FfiDestroyerString{}.Destroy(r.ContentBlake3Hex)
}

type FfiConverterRheaUploadReport struct{}

var FfiConverterRheaUploadReportINSTANCE = FfiConverterRheaUploadReport{}

func (c FfiConverterRheaUploadReport) Lift(rb RustBufferI) RheaUploadReport {
	return LiftFromRustBuffer[RheaUploadReport](c, rb)
}

func (c FfiConverterRheaUploadReport) Read(reader io.Reader) RheaUploadReport {
	return RheaUploadReport{
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint32INSTANCE.Read(reader),
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterStringINSTANCE.Read(reader),
	}
}

func (c FfiConverterRheaUploadReport) Lower(value RheaUploadReport) C.RustBuffer {
	return LowerIntoRustBuffer[RheaUploadReport](c, value)
}

func (c FfiConverterRheaUploadReport) LowerExternal(value RheaUploadReport) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[RheaUploadReport](c, value))
}

func (c FfiConverterRheaUploadReport) Write(writer io.Writer, value RheaUploadReport) {
	FfiConverterStringINSTANCE.Write(writer, value.ArtifactId)
	FfiConverterUint64INSTANCE.Write(writer, value.Version)
	FfiConverterStringINSTANCE.Write(writer, value.MediaType)
	FfiConverterUint64INSTANCE.Write(writer, value.TotalBytes)
	FfiConverterUint32INSTANCE.Write(writer, value.ChunkCount)
	FfiConverterStringINSTANCE.Write(writer, value.ManifestBlake3Hex)
	FfiConverterStringINSTANCE.Write(writer, value.ContentBlake3Hex)
}

type FfiDestroyerRheaUploadReport struct{}

func (_ FfiDestroyerRheaUploadReport) Destroy(value RheaUploadReport) {
	value.Destroy()
}

type RheaError struct {
	err error
}

// Convenience method to turn *RheaError into error
// Avoiding treating nil pointer as non nil error interface
func (err *RheaError) AsError() error {
	if err == nil {
		return nil
	} else {
		return err
	}
}

func (err RheaError) Error() string {
	return fmt.Sprintf("RheaError: %s", err.err.Error())
}

func (err RheaError) Unwrap() error {
	return err.err
}

// Err* are used for checking error type with `errors.Is`
var ErrRheaErrorConfig = fmt.Errorf("RheaErrorConfig")
var ErrRheaErrorTransport = fmt.Errorf("RheaErrorTransport")
var ErrRheaErrorTls = fmt.Errorf("RheaErrorTls")
var ErrRheaErrorAuth = fmt.Errorf("RheaErrorAuth")
var ErrRheaErrorTimeout = fmt.Errorf("RheaErrorTimeout")
var ErrRheaErrorDialect = fmt.Errorf("RheaErrorDialect")
var ErrRheaErrorIntegrity = fmt.Errorf("RheaErrorIntegrity")
var ErrRheaErrorServer = fmt.Errorf("RheaErrorServer")
var ErrRheaErrorPoolClosed = fmt.Errorf("RheaErrorPoolClosed")
var ErrRheaErrorIo = fmt.Errorf("RheaErrorIo")
var ErrRheaErrorRuntime = fmt.Errorf("RheaErrorRuntime")

// Variant structs
type RheaErrorConfig struct {
	Message string
}

func NewRheaErrorConfig(
	message string,
) *RheaError {
	return &RheaError{err: &RheaErrorConfig{
		Message: message}}
}

func (e RheaErrorConfig) destroy() {
	FfiDestroyerString{}.Destroy(e.Message)
}

func (err RheaErrorConfig) Error() string {
	return fmt.Sprint("Config",
		": ",

		"Message=",
		err.Message,
	)
}

func (self RheaErrorConfig) Is(target error) bool {
	return target == ErrRheaErrorConfig
}

type RheaErrorTransport struct {
	Message string
}

func NewRheaErrorTransport(
	message string,
) *RheaError {
	return &RheaError{err: &RheaErrorTransport{
		Message: message}}
}

func (e RheaErrorTransport) destroy() {
	FfiDestroyerString{}.Destroy(e.Message)
}

func (err RheaErrorTransport) Error() string {
	return fmt.Sprint("Transport",
		": ",

		"Message=",
		err.Message,
	)
}

func (self RheaErrorTransport) Is(target error) bool {
	return target == ErrRheaErrorTransport
}

type RheaErrorTls struct {
	Message string
}

func NewRheaErrorTls(
	message string,
) *RheaError {
	return &RheaError{err: &RheaErrorTls{
		Message: message}}
}

func (e RheaErrorTls) destroy() {
	FfiDestroyerString{}.Destroy(e.Message)
}

func (err RheaErrorTls) Error() string {
	return fmt.Sprint("Tls",
		": ",

		"Message=",
		err.Message,
	)
}

func (self RheaErrorTls) Is(target error) bool {
	return target == ErrRheaErrorTls
}

type RheaErrorAuth struct {
	Message string
}

func NewRheaErrorAuth(
	message string,
) *RheaError {
	return &RheaError{err: &RheaErrorAuth{
		Message: message}}
}

func (e RheaErrorAuth) destroy() {
	FfiDestroyerString{}.Destroy(e.Message)
}

func (err RheaErrorAuth) Error() string {
	return fmt.Sprint("Auth",
		": ",

		"Message=",
		err.Message,
	)
}

func (self RheaErrorAuth) Is(target error) bool {
	return target == ErrRheaErrorAuth
}

type RheaErrorTimeout struct {
	Operation string
	TimeoutMs uint64
	Message   string
}

func NewRheaErrorTimeout(
	operation string,
	timeoutMs uint64,
	message string,
) *RheaError {
	return &RheaError{err: &RheaErrorTimeout{
		Operation: operation,
		TimeoutMs: timeoutMs,
		Message:   message}}
}

func (e RheaErrorTimeout) destroy() {
	FfiDestroyerString{}.Destroy(e.Operation)
	FfiDestroyerUint64{}.Destroy(e.TimeoutMs)
	FfiDestroyerString{}.Destroy(e.Message)
}

func (err RheaErrorTimeout) Error() string {
	return fmt.Sprint("Timeout",
		": ",

		"Operation=",
		err.Operation,
		", ",
		"TimeoutMs=",
		err.TimeoutMs,
		", ",
		"Message=",
		err.Message,
	)
}

func (self RheaErrorTimeout) Is(target error) bool {
	return target == ErrRheaErrorTimeout
}

type RheaErrorDialect struct {
	Code         string
	Message      string
	Location     *RheaErrorLocation
	ExpectedType *string
	ReceivedType *string
	StepIndex    *uint32
	Hint         *string
}

func NewRheaErrorDialect(
	code string,
	message string,
	location *RheaErrorLocation,
	expectedType *string,
	receivedType *string,
	stepIndex *uint32,
	hint *string,
) *RheaError {
	return &RheaError{err: &RheaErrorDialect{
		Code:         code,
		Message:      message,
		Location:     location,
		ExpectedType: expectedType,
		ReceivedType: receivedType,
		StepIndex:    stepIndex,
		Hint:         hint}}
}

func (e RheaErrorDialect) destroy() {
	FfiDestroyerString{}.Destroy(e.Code)
	FfiDestroyerString{}.Destroy(e.Message)
	FfiDestroyerOptionalRheaErrorLocation{}.Destroy(e.Location)
	FfiDestroyerOptionalString{}.Destroy(e.ExpectedType)
	FfiDestroyerOptionalString{}.Destroy(e.ReceivedType)
	FfiDestroyerOptionalUint32{}.Destroy(e.StepIndex)
	FfiDestroyerOptionalString{}.Destroy(e.Hint)
}

func (err RheaErrorDialect) Error() string {
	return fmt.Sprint("Dialect",
		": ",

		"Code=",
		err.Code,
		", ",
		"Message=",
		err.Message,
		", ",
		"Location=",
		err.Location,
		", ",
		"ExpectedType=",
		err.ExpectedType,
		", ",
		"ReceivedType=",
		err.ReceivedType,
		", ",
		"StepIndex=",
		err.StepIndex,
		", ",
		"Hint=",
		err.Hint,
	)
}

func (self RheaErrorDialect) Is(target error) bool {
	return target == ErrRheaErrorDialect
}

type RheaErrorIntegrity struct {
	Message string
}

func NewRheaErrorIntegrity(
	message string,
) *RheaError {
	return &RheaError{err: &RheaErrorIntegrity{
		Message: message}}
}

func (e RheaErrorIntegrity) destroy() {
	FfiDestroyerString{}.Destroy(e.Message)
}

func (err RheaErrorIntegrity) Error() string {
	return fmt.Sprint("Integrity",
		": ",

		"Message=",
		err.Message,
	)
}

func (self RheaErrorIntegrity) Is(target error) bool {
	return target == ErrRheaErrorIntegrity
}

type RheaErrorServer struct {
	Code      string
	Message   string
	StepIndex *uint32
	Hint      *string
}

func NewRheaErrorServer(
	code string,
	message string,
	stepIndex *uint32,
	hint *string,
) *RheaError {
	return &RheaError{err: &RheaErrorServer{
		Code:      code,
		Message:   message,
		StepIndex: stepIndex,
		Hint:      hint}}
}

func (e RheaErrorServer) destroy() {
	FfiDestroyerString{}.Destroy(e.Code)
	FfiDestroyerString{}.Destroy(e.Message)
	FfiDestroyerOptionalUint32{}.Destroy(e.StepIndex)
	FfiDestroyerOptionalString{}.Destroy(e.Hint)
}

func (err RheaErrorServer) Error() string {
	return fmt.Sprint("Server",
		": ",

		"Code=",
		err.Code,
		", ",
		"Message=",
		err.Message,
		", ",
		"StepIndex=",
		err.StepIndex,
		", ",
		"Hint=",
		err.Hint,
	)
}

func (self RheaErrorServer) Is(target error) bool {
	return target == ErrRheaErrorServer
}

type RheaErrorPoolClosed struct {
}

func NewRheaErrorPoolClosed() *RheaError {
	return &RheaError{err: &RheaErrorPoolClosed{}}
}

func (e RheaErrorPoolClosed) destroy() {
}

func (err RheaErrorPoolClosed) Error() string {
	return fmt.Sprint("PoolClosed")
}

func (self RheaErrorPoolClosed) Is(target error) bool {
	return target == ErrRheaErrorPoolClosed
}

type RheaErrorIo struct {
	Message string
}

func NewRheaErrorIo(
	message string,
) *RheaError {
	return &RheaError{err: &RheaErrorIo{
		Message: message}}
}

func (e RheaErrorIo) destroy() {
	FfiDestroyerString{}.Destroy(e.Message)
}

func (err RheaErrorIo) Error() string {
	return fmt.Sprint("Io",
		": ",

		"Message=",
		err.Message,
	)
}

func (self RheaErrorIo) Is(target error) bool {
	return target == ErrRheaErrorIo
}

type RheaErrorRuntime struct {
	Message string
}

func NewRheaErrorRuntime(
	message string,
) *RheaError {
	return &RheaError{err: &RheaErrorRuntime{
		Message: message}}
}

func (e RheaErrorRuntime) destroy() {
	FfiDestroyerString{}.Destroy(e.Message)
}

func (err RheaErrorRuntime) Error() string {
	return fmt.Sprint("Runtime",
		": ",

		"Message=",
		err.Message,
	)
}

func (self RheaErrorRuntime) Is(target error) bool {
	return target == ErrRheaErrorRuntime
}

type FfiConverterRheaError struct{}

var FfiConverterRheaErrorINSTANCE = FfiConverterRheaError{}

func (c FfiConverterRheaError) Lift(eb RustBufferI) *RheaError {
	return LiftFromRustBuffer[*RheaError](c, eb)
}

func (c FfiConverterRheaError) Lower(value *RheaError) C.RustBuffer {
	return LowerIntoRustBuffer[*RheaError](c, value)
}

func (c FfiConverterRheaError) LowerExternal(value *RheaError) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[*RheaError](c, value))
}

func (c FfiConverterRheaError) Read(reader io.Reader) *RheaError {
	errorID := readUint32(reader)

	switch errorID {
	case 1:
		return &RheaError{&RheaErrorConfig{
			Message: FfiConverterStringINSTANCE.Read(reader),
		}}
	case 2:
		return &RheaError{&RheaErrorTransport{
			Message: FfiConverterStringINSTANCE.Read(reader),
		}}
	case 3:
		return &RheaError{&RheaErrorTls{
			Message: FfiConverterStringINSTANCE.Read(reader),
		}}
	case 4:
		return &RheaError{&RheaErrorAuth{
			Message: FfiConverterStringINSTANCE.Read(reader),
		}}
	case 5:
		return &RheaError{&RheaErrorTimeout{
			Operation: FfiConverterStringINSTANCE.Read(reader),
			TimeoutMs: FfiConverterUint64INSTANCE.Read(reader),
			Message:   FfiConverterStringINSTANCE.Read(reader),
		}}
	case 6:
		return &RheaError{&RheaErrorDialect{
			Code:         FfiConverterStringINSTANCE.Read(reader),
			Message:      FfiConverterStringINSTANCE.Read(reader),
			Location:     FfiConverterOptionalRheaErrorLocationINSTANCE.Read(reader),
			ExpectedType: FfiConverterOptionalStringINSTANCE.Read(reader),
			ReceivedType: FfiConverterOptionalStringINSTANCE.Read(reader),
			StepIndex:    FfiConverterOptionalUint32INSTANCE.Read(reader),
			Hint:         FfiConverterOptionalStringINSTANCE.Read(reader),
		}}
	case 7:
		return &RheaError{&RheaErrorIntegrity{
			Message: FfiConverterStringINSTANCE.Read(reader),
		}}
	case 8:
		return &RheaError{&RheaErrorServer{
			Code:      FfiConverterStringINSTANCE.Read(reader),
			Message:   FfiConverterStringINSTANCE.Read(reader),
			StepIndex: FfiConverterOptionalUint32INSTANCE.Read(reader),
			Hint:      FfiConverterOptionalStringINSTANCE.Read(reader),
		}}
	case 9:
		return &RheaError{&RheaErrorPoolClosed{}}
	case 10:
		return &RheaError{&RheaErrorIo{
			Message: FfiConverterStringINSTANCE.Read(reader),
		}}
	case 11:
		return &RheaError{&RheaErrorRuntime{
			Message: FfiConverterStringINSTANCE.Read(reader),
		}}
	default:
		panic(fmt.Sprintf("Unknown error code %d in FfiConverterRheaError.Read()", errorID))
	}
}

func (c FfiConverterRheaError) Write(writer io.Writer, value *RheaError) {
	switch variantValue := value.err.(type) {
	case *RheaErrorConfig:
		writeInt32(writer, 1)
		FfiConverterStringINSTANCE.Write(writer, variantValue.Message)
	case *RheaErrorTransport:
		writeInt32(writer, 2)
		FfiConverterStringINSTANCE.Write(writer, variantValue.Message)
	case *RheaErrorTls:
		writeInt32(writer, 3)
		FfiConverterStringINSTANCE.Write(writer, variantValue.Message)
	case *RheaErrorAuth:
		writeInt32(writer, 4)
		FfiConverterStringINSTANCE.Write(writer, variantValue.Message)
	case *RheaErrorTimeout:
		writeInt32(writer, 5)
		FfiConverterStringINSTANCE.Write(writer, variantValue.Operation)
		FfiConverterUint64INSTANCE.Write(writer, variantValue.TimeoutMs)
		FfiConverterStringINSTANCE.Write(writer, variantValue.Message)
	case *RheaErrorDialect:
		writeInt32(writer, 6)
		FfiConverterStringINSTANCE.Write(writer, variantValue.Code)
		FfiConverterStringINSTANCE.Write(writer, variantValue.Message)
		FfiConverterOptionalRheaErrorLocationINSTANCE.Write(writer, variantValue.Location)
		FfiConverterOptionalStringINSTANCE.Write(writer, variantValue.ExpectedType)
		FfiConverterOptionalStringINSTANCE.Write(writer, variantValue.ReceivedType)
		FfiConverterOptionalUint32INSTANCE.Write(writer, variantValue.StepIndex)
		FfiConverterOptionalStringINSTANCE.Write(writer, variantValue.Hint)
	case *RheaErrorIntegrity:
		writeInt32(writer, 7)
		FfiConverterStringINSTANCE.Write(writer, variantValue.Message)
	case *RheaErrorServer:
		writeInt32(writer, 8)
		FfiConverterStringINSTANCE.Write(writer, variantValue.Code)
		FfiConverterStringINSTANCE.Write(writer, variantValue.Message)
		FfiConverterOptionalUint32INSTANCE.Write(writer, variantValue.StepIndex)
		FfiConverterOptionalStringINSTANCE.Write(writer, variantValue.Hint)
	case *RheaErrorPoolClosed:
		writeInt32(writer, 9)
	case *RheaErrorIo:
		writeInt32(writer, 10)
		FfiConverterStringINSTANCE.Write(writer, variantValue.Message)
	case *RheaErrorRuntime:
		writeInt32(writer, 11)
		FfiConverterStringINSTANCE.Write(writer, variantValue.Message)
	default:
		_ = variantValue
		panic(fmt.Sprintf("invalid error value `%v` in FfiConverterRheaError.Write", value))
	}
}

type FfiDestroyerRheaError struct{}

func (_ FfiDestroyerRheaError) Destroy(value *RheaError) {
	switch variantValue := value.err.(type) {
	case RheaErrorConfig:
		variantValue.destroy()
	case RheaErrorTransport:
		variantValue.destroy()
	case RheaErrorTls:
		variantValue.destroy()
	case RheaErrorAuth:
		variantValue.destroy()
	case RheaErrorTimeout:
		variantValue.destroy()
	case RheaErrorDialect:
		variantValue.destroy()
	case RheaErrorIntegrity:
		variantValue.destroy()
	case RheaErrorServer:
		variantValue.destroy()
	case RheaErrorPoolClosed:
		variantValue.destroy()
	case RheaErrorIo:
		variantValue.destroy()
	case RheaErrorRuntime:
		variantValue.destroy()
	default:
		_ = variantValue
		panic(fmt.Sprintf("invalid error value `%v` in FfiDestroyerRheaError.Destroy", value))
	}
}

type FfiConverterOptionalUint32 struct{}

var FfiConverterOptionalUint32INSTANCE = FfiConverterOptionalUint32{}

func (c FfiConverterOptionalUint32) Lift(rb RustBufferI) *uint32 {
	return LiftFromRustBuffer[*uint32](c, rb)
}

func (_ FfiConverterOptionalUint32) Read(reader io.Reader) *uint32 {
	if readInt8(reader) == 0 {
		return nil
	}
	temp := FfiConverterUint32INSTANCE.Read(reader)
	return &temp
}

func (c FfiConverterOptionalUint32) Lower(value *uint32) C.RustBuffer {
	return LowerIntoRustBuffer[*uint32](c, value)
}

func (c FfiConverterOptionalUint32) LowerExternal(value *uint32) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[*uint32](c, value))
}

func (_ FfiConverterOptionalUint32) Write(writer io.Writer, value *uint32) {
	if value == nil {
		writeInt8(writer, 0)
	} else {
		writeInt8(writer, 1)
		FfiConverterUint32INSTANCE.Write(writer, *value)
	}
}

type FfiDestroyerOptionalUint32 struct{}

func (_ FfiDestroyerOptionalUint32) Destroy(value *uint32) {
	if value != nil {
		FfiDestroyerUint32{}.Destroy(*value)
	}
}

type FfiConverterOptionalUint64 struct{}

var FfiConverterOptionalUint64INSTANCE = FfiConverterOptionalUint64{}

func (c FfiConverterOptionalUint64) Lift(rb RustBufferI) *uint64 {
	return LiftFromRustBuffer[*uint64](c, rb)
}

func (_ FfiConverterOptionalUint64) Read(reader io.Reader) *uint64 {
	if readInt8(reader) == 0 {
		return nil
	}
	temp := FfiConverterUint64INSTANCE.Read(reader)
	return &temp
}

func (c FfiConverterOptionalUint64) Lower(value *uint64) C.RustBuffer {
	return LowerIntoRustBuffer[*uint64](c, value)
}

func (c FfiConverterOptionalUint64) LowerExternal(value *uint64) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[*uint64](c, value))
}

func (_ FfiConverterOptionalUint64) Write(writer io.Writer, value *uint64) {
	if value == nil {
		writeInt8(writer, 0)
	} else {
		writeInt8(writer, 1)
		FfiConverterUint64INSTANCE.Write(writer, *value)
	}
}

type FfiDestroyerOptionalUint64 struct{}

func (_ FfiDestroyerOptionalUint64) Destroy(value *uint64) {
	if value != nil {
		FfiDestroyerUint64{}.Destroy(*value)
	}
}

type FfiConverterOptionalBool struct{}

var FfiConverterOptionalBoolINSTANCE = FfiConverterOptionalBool{}

func (c FfiConverterOptionalBool) Lift(rb RustBufferI) *bool {
	return LiftFromRustBuffer[*bool](c, rb)
}

func (_ FfiConverterOptionalBool) Read(reader io.Reader) *bool {
	if readInt8(reader) == 0 {
		return nil
	}
	temp := FfiConverterBoolINSTANCE.Read(reader)
	return &temp
}

func (c FfiConverterOptionalBool) Lower(value *bool) C.RustBuffer {
	return LowerIntoRustBuffer[*bool](c, value)
}

func (c FfiConverterOptionalBool) LowerExternal(value *bool) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[*bool](c, value))
}

func (_ FfiConverterOptionalBool) Write(writer io.Writer, value *bool) {
	if value == nil {
		writeInt8(writer, 0)
	} else {
		writeInt8(writer, 1)
		FfiConverterBoolINSTANCE.Write(writer, *value)
	}
}

type FfiDestroyerOptionalBool struct{}

func (_ FfiDestroyerOptionalBool) Destroy(value *bool) {
	if value != nil {
		FfiDestroyerBool{}.Destroy(*value)
	}
}

type FfiConverterOptionalString struct{}

var FfiConverterOptionalStringINSTANCE = FfiConverterOptionalString{}

func (c FfiConverterOptionalString) Lift(rb RustBufferI) *string {
	return LiftFromRustBuffer[*string](c, rb)
}

func (_ FfiConverterOptionalString) Read(reader io.Reader) *string {
	if readInt8(reader) == 0 {
		return nil
	}
	temp := FfiConverterStringINSTANCE.Read(reader)
	return &temp
}

func (c FfiConverterOptionalString) Lower(value *string) C.RustBuffer {
	return LowerIntoRustBuffer[*string](c, value)
}

func (c FfiConverterOptionalString) LowerExternal(value *string) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[*string](c, value))
}

func (_ FfiConverterOptionalString) Write(writer io.Writer, value *string) {
	if value == nil {
		writeInt8(writer, 0)
	} else {
		writeInt8(writer, 1)
		FfiConverterStringINSTANCE.Write(writer, *value)
	}
}

type FfiDestroyerOptionalString struct{}

func (_ FfiDestroyerOptionalString) Destroy(value *string) {
	if value != nil {
		FfiDestroyerString{}.Destroy(*value)
	}
}

type FfiConverterOptionalBytes struct{}

var FfiConverterOptionalBytesINSTANCE = FfiConverterOptionalBytes{}

func (c FfiConverterOptionalBytes) Lift(rb RustBufferI) *[]byte {
	return LiftFromRustBuffer[*[]byte](c, rb)
}

func (_ FfiConverterOptionalBytes) Read(reader io.Reader) *[]byte {
	if readInt8(reader) == 0 {
		return nil
	}
	temp := FfiConverterBytesINSTANCE.Read(reader)
	return &temp
}

func (c FfiConverterOptionalBytes) Lower(value *[]byte) C.RustBuffer {
	return LowerIntoRustBuffer[*[]byte](c, value)
}

func (c FfiConverterOptionalBytes) LowerExternal(value *[]byte) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[*[]byte](c, value))
}

func (_ FfiConverterOptionalBytes) Write(writer io.Writer, value *[]byte) {
	if value == nil {
		writeInt8(writer, 0)
	} else {
		writeInt8(writer, 1)
		FfiConverterBytesINSTANCE.Write(writer, *value)
	}
}

type FfiDestroyerOptionalBytes struct{}

func (_ FfiDestroyerOptionalBytes) Destroy(value *[]byte) {
	if value != nil {
		FfiDestroyerBytes{}.Destroy(*value)
	}
}

type FfiConverterOptionalRheaDownloadOptions struct{}

var FfiConverterOptionalRheaDownloadOptionsINSTANCE = FfiConverterOptionalRheaDownloadOptions{}

func (c FfiConverterOptionalRheaDownloadOptions) Lift(rb RustBufferI) *RheaDownloadOptions {
	return LiftFromRustBuffer[*RheaDownloadOptions](c, rb)
}

func (_ FfiConverterOptionalRheaDownloadOptions) Read(reader io.Reader) *RheaDownloadOptions {
	if readInt8(reader) == 0 {
		return nil
	}
	temp := FfiConverterRheaDownloadOptionsINSTANCE.Read(reader)
	return &temp
}

func (c FfiConverterOptionalRheaDownloadOptions) Lower(value *RheaDownloadOptions) C.RustBuffer {
	return LowerIntoRustBuffer[*RheaDownloadOptions](c, value)
}

func (c FfiConverterOptionalRheaDownloadOptions) LowerExternal(value *RheaDownloadOptions) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[*RheaDownloadOptions](c, value))
}

func (_ FfiConverterOptionalRheaDownloadOptions) Write(writer io.Writer, value *RheaDownloadOptions) {
	if value == nil {
		writeInt8(writer, 0)
	} else {
		writeInt8(writer, 1)
		FfiConverterRheaDownloadOptionsINSTANCE.Write(writer, *value)
	}
}

type FfiDestroyerOptionalRheaDownloadOptions struct{}

func (_ FfiDestroyerOptionalRheaDownloadOptions) Destroy(value *RheaDownloadOptions) {
	if value != nil {
		FfiDestroyerRheaDownloadOptions{}.Destroy(*value)
	}
}

type FfiConverterOptionalRheaErrorLocation struct{}

var FfiConverterOptionalRheaErrorLocationINSTANCE = FfiConverterOptionalRheaErrorLocation{}

func (c FfiConverterOptionalRheaErrorLocation) Lift(rb RustBufferI) *RheaErrorLocation {
	return LiftFromRustBuffer[*RheaErrorLocation](c, rb)
}

func (_ FfiConverterOptionalRheaErrorLocation) Read(reader io.Reader) *RheaErrorLocation {
	if readInt8(reader) == 0 {
		return nil
	}
	temp := FfiConverterRheaErrorLocationINSTANCE.Read(reader)
	return &temp
}

func (c FfiConverterOptionalRheaErrorLocation) Lower(value *RheaErrorLocation) C.RustBuffer {
	return LowerIntoRustBuffer[*RheaErrorLocation](c, value)
}

func (c FfiConverterOptionalRheaErrorLocation) LowerExternal(value *RheaErrorLocation) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[*RheaErrorLocation](c, value))
}

func (_ FfiConverterOptionalRheaErrorLocation) Write(writer io.Writer, value *RheaErrorLocation) {
	if value == nil {
		writeInt8(writer, 0)
	} else {
		writeInt8(writer, 1)
		FfiConverterRheaErrorLocationINSTANCE.Write(writer, *value)
	}
}

type FfiDestroyerOptionalRheaErrorLocation struct{}

func (_ FfiDestroyerOptionalRheaErrorLocation) Destroy(value *RheaErrorLocation) {
	if value != nil {
		FfiDestroyerRheaErrorLocation{}.Destroy(*value)
	}
}

type FfiConverterOptionalRheaReplicationHealth struct{}

var FfiConverterOptionalRheaReplicationHealthINSTANCE = FfiConverterOptionalRheaReplicationHealth{}

func (c FfiConverterOptionalRheaReplicationHealth) Lift(rb RustBufferI) *RheaReplicationHealth {
	return LiftFromRustBuffer[*RheaReplicationHealth](c, rb)
}

func (_ FfiConverterOptionalRheaReplicationHealth) Read(reader io.Reader) *RheaReplicationHealth {
	if readInt8(reader) == 0 {
		return nil
	}
	temp := FfiConverterRheaReplicationHealthINSTANCE.Read(reader)
	return &temp
}

func (c FfiConverterOptionalRheaReplicationHealth) Lower(value *RheaReplicationHealth) C.RustBuffer {
	return LowerIntoRustBuffer[*RheaReplicationHealth](c, value)
}

func (c FfiConverterOptionalRheaReplicationHealth) LowerExternal(value *RheaReplicationHealth) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[*RheaReplicationHealth](c, value))
}

func (_ FfiConverterOptionalRheaReplicationHealth) Write(writer io.Writer, value *RheaReplicationHealth) {
	if value == nil {
		writeInt8(writer, 0)
	} else {
		writeInt8(writer, 1)
		FfiConverterRheaReplicationHealthINSTANCE.Write(writer, *value)
	}
}

type FfiDestroyerOptionalRheaReplicationHealth struct{}

func (_ FfiDestroyerOptionalRheaReplicationHealth) Destroy(value *RheaReplicationHealth) {
	if value != nil {
		FfiDestroyerRheaReplicationHealth{}.Destroy(*value)
	}
}

type FfiConverterOptionalRheaUploadOptions struct{}

var FfiConverterOptionalRheaUploadOptionsINSTANCE = FfiConverterOptionalRheaUploadOptions{}

func (c FfiConverterOptionalRheaUploadOptions) Lift(rb RustBufferI) *RheaUploadOptions {
	return LiftFromRustBuffer[*RheaUploadOptions](c, rb)
}

func (_ FfiConverterOptionalRheaUploadOptions) Read(reader io.Reader) *RheaUploadOptions {
	if readInt8(reader) == 0 {
		return nil
	}
	temp := FfiConverterRheaUploadOptionsINSTANCE.Read(reader)
	return &temp
}

func (c FfiConverterOptionalRheaUploadOptions) Lower(value *RheaUploadOptions) C.RustBuffer {
	return LowerIntoRustBuffer[*RheaUploadOptions](c, value)
}

func (c FfiConverterOptionalRheaUploadOptions) LowerExternal(value *RheaUploadOptions) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[*RheaUploadOptions](c, value))
}

func (_ FfiConverterOptionalRheaUploadOptions) Write(writer io.Writer, value *RheaUploadOptions) {
	if value == nil {
		writeInt8(writer, 0)
	} else {
		writeInt8(writer, 1)
		FfiConverterRheaUploadOptionsINSTANCE.Write(writer, *value)
	}
}

type FfiDestroyerOptionalRheaUploadOptions struct{}

func (_ FfiDestroyerOptionalRheaUploadOptions) Destroy(value *RheaUploadOptions) {
	if value != nil {
		FfiDestroyerRheaUploadOptions{}.Destroy(*value)
	}
}

type FfiConverterSequenceString struct{}

var FfiConverterSequenceStringINSTANCE = FfiConverterSequenceString{}

func (c FfiConverterSequenceString) Lift(rb RustBufferI) []string {
	return LiftFromRustBuffer[[]string](c, rb)
}

func (c FfiConverterSequenceString) Read(reader io.Reader) []string {
	length := readInt32(reader)
	if length == 0 {
		return nil
	}
	result := make([]string, 0, length)
	for i := int32(0); i < length; i++ {
		result = append(result, FfiConverterStringINSTANCE.Read(reader))
	}
	return result
}

func (c FfiConverterSequenceString) Lower(value []string) C.RustBuffer {
	return LowerIntoRustBuffer[[]string](c, value)
}

func (c FfiConverterSequenceString) LowerExternal(value []string) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[[]string](c, value))
}

func (c FfiConverterSequenceString) Write(writer io.Writer, value []string) {
	if len(value) > math.MaxInt32 {
		panic("[]string is too large to fit into Int32")
	}

	writeInt32(writer, int32(len(value)))
	for _, item := range value {
		FfiConverterStringINSTANCE.Write(writer, item)
	}
}

type FfiDestroyerSequenceString struct{}

func (FfiDestroyerSequenceString) Destroy(sequence []string) {
	for _, value := range sequence {
		FfiDestroyerString{}.Destroy(value)
	}
}

type FfiConverterSequenceRheaChunkUploadAck struct{}

var FfiConverterSequenceRheaChunkUploadAckINSTANCE = FfiConverterSequenceRheaChunkUploadAck{}

func (c FfiConverterSequenceRheaChunkUploadAck) Lift(rb RustBufferI) []RheaChunkUploadAck {
	return LiftFromRustBuffer[[]RheaChunkUploadAck](c, rb)
}

func (c FfiConverterSequenceRheaChunkUploadAck) Read(reader io.Reader) []RheaChunkUploadAck {
	length := readInt32(reader)
	if length == 0 {
		return nil
	}
	result := make([]RheaChunkUploadAck, 0, length)
	for i := int32(0); i < length; i++ {
		result = append(result, FfiConverterRheaChunkUploadAckINSTANCE.Read(reader))
	}
	return result
}

func (c FfiConverterSequenceRheaChunkUploadAck) Lower(value []RheaChunkUploadAck) C.RustBuffer {
	return LowerIntoRustBuffer[[]RheaChunkUploadAck](c, value)
}

func (c FfiConverterSequenceRheaChunkUploadAck) LowerExternal(value []RheaChunkUploadAck) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[[]RheaChunkUploadAck](c, value))
}

func (c FfiConverterSequenceRheaChunkUploadAck) Write(writer io.Writer, value []RheaChunkUploadAck) {
	if len(value) > math.MaxInt32 {
		panic("[]RheaChunkUploadAck is too large to fit into Int32")
	}

	writeInt32(writer, int32(len(value)))
	for _, item := range value {
		FfiConverterRheaChunkUploadAckINSTANCE.Write(writer, item)
	}
}

type FfiDestroyerSequenceRheaChunkUploadAck struct{}

func (FfiDestroyerSequenceRheaChunkUploadAck) Destroy(sequence []RheaChunkUploadAck) {
	for _, value := range sequence {
		FfiDestroyerRheaChunkUploadAck{}.Destroy(value)
	}
}

type FfiConverterSequenceRheaDamagedChunkInfo struct{}

var FfiConverterSequenceRheaDamagedChunkInfoINSTANCE = FfiConverterSequenceRheaDamagedChunkInfo{}

func (c FfiConverterSequenceRheaDamagedChunkInfo) Lift(rb RustBufferI) []RheaDamagedChunkInfo {
	return LiftFromRustBuffer[[]RheaDamagedChunkInfo](c, rb)
}

func (c FfiConverterSequenceRheaDamagedChunkInfo) Read(reader io.Reader) []RheaDamagedChunkInfo {
	length := readInt32(reader)
	if length == 0 {
		return nil
	}
	result := make([]RheaDamagedChunkInfo, 0, length)
	for i := int32(0); i < length; i++ {
		result = append(result, FfiConverterRheaDamagedChunkInfoINSTANCE.Read(reader))
	}
	return result
}

func (c FfiConverterSequenceRheaDamagedChunkInfo) Lower(value []RheaDamagedChunkInfo) C.RustBuffer {
	return LowerIntoRustBuffer[[]RheaDamagedChunkInfo](c, value)
}

func (c FfiConverterSequenceRheaDamagedChunkInfo) LowerExternal(value []RheaDamagedChunkInfo) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[[]RheaDamagedChunkInfo](c, value))
}

func (c FfiConverterSequenceRheaDamagedChunkInfo) Write(writer io.Writer, value []RheaDamagedChunkInfo) {
	if len(value) > math.MaxInt32 {
		panic("[]RheaDamagedChunkInfo is too large to fit into Int32")
	}

	writeInt32(writer, int32(len(value)))
	for _, item := range value {
		FfiConverterRheaDamagedChunkInfoINSTANCE.Write(writer, item)
	}
}

type FfiDestroyerSequenceRheaDamagedChunkInfo struct{}

func (FfiDestroyerSequenceRheaDamagedChunkInfo) Destroy(sequence []RheaDamagedChunkInfo) {
	for _, value := range sequence {
		FfiDestroyerRheaDamagedChunkInfo{}.Destroy(value)
	}
}

type FfiConverterSequenceRheaEndpoint struct{}

var FfiConverterSequenceRheaEndpointINSTANCE = FfiConverterSequenceRheaEndpoint{}

func (c FfiConverterSequenceRheaEndpoint) Lift(rb RustBufferI) []RheaEndpoint {
	return LiftFromRustBuffer[[]RheaEndpoint](c, rb)
}

func (c FfiConverterSequenceRheaEndpoint) Read(reader io.Reader) []RheaEndpoint {
	length := readInt32(reader)
	if length == 0 {
		return nil
	}
	result := make([]RheaEndpoint, 0, length)
	for i := int32(0); i < length; i++ {
		result = append(result, FfiConverterRheaEndpointINSTANCE.Read(reader))
	}
	return result
}

func (c FfiConverterSequenceRheaEndpoint) Lower(value []RheaEndpoint) C.RustBuffer {
	return LowerIntoRustBuffer[[]RheaEndpoint](c, value)
}

func (c FfiConverterSequenceRheaEndpoint) LowerExternal(value []RheaEndpoint) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[[]RheaEndpoint](c, value))
}

func (c FfiConverterSequenceRheaEndpoint) Write(writer io.Writer, value []RheaEndpoint) {
	if len(value) > math.MaxInt32 {
		panic("[]RheaEndpoint is too large to fit into Int32")
	}

	writeInt32(writer, int32(len(value)))
	for _, item := range value {
		FfiConverterRheaEndpointINSTANCE.Write(writer, item)
	}
}

type FfiDestroyerSequenceRheaEndpoint struct{}

func (FfiDestroyerSequenceRheaEndpoint) Destroy(sequence []RheaEndpoint) {
	for _, value := range sequence {
		FfiDestroyerRheaEndpoint{}.Destroy(value)
	}
}

type FfiConverterSequenceRheaPoolHealth struct{}

var FfiConverterSequenceRheaPoolHealthINSTANCE = FfiConverterSequenceRheaPoolHealth{}

func (c FfiConverterSequenceRheaPoolHealth) Lift(rb RustBufferI) []RheaPoolHealth {
	return LiftFromRustBuffer[[]RheaPoolHealth](c, rb)
}

func (c FfiConverterSequenceRheaPoolHealth) Read(reader io.Reader) []RheaPoolHealth {
	length := readInt32(reader)
	if length == 0 {
		return nil
	}
	result := make([]RheaPoolHealth, 0, length)
	for i := int32(0); i < length; i++ {
		result = append(result, FfiConverterRheaPoolHealthINSTANCE.Read(reader))
	}
	return result
}

func (c FfiConverterSequenceRheaPoolHealth) Lower(value []RheaPoolHealth) C.RustBuffer {
	return LowerIntoRustBuffer[[]RheaPoolHealth](c, value)
}

func (c FfiConverterSequenceRheaPoolHealth) LowerExternal(value []RheaPoolHealth) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[[]RheaPoolHealth](c, value))
}

func (c FfiConverterSequenceRheaPoolHealth) Write(writer io.Writer, value []RheaPoolHealth) {
	if len(value) > math.MaxInt32 {
		panic("[]RheaPoolHealth is too large to fit into Int32")
	}

	writeInt32(writer, int32(len(value)))
	for _, item := range value {
		FfiConverterRheaPoolHealthINSTANCE.Write(writer, item)
	}
}

type FfiDestroyerSequenceRheaPoolHealth struct{}

func (FfiDestroyerSequenceRheaPoolHealth) Destroy(sequence []RheaPoolHealth) {
	for _, value := range sequence {
		FfiDestroyerRheaPoolHealth{}.Destroy(value)
	}
}

type FfiConverterSequenceRheaReadOnlyPartInfo struct{}

var FfiConverterSequenceRheaReadOnlyPartInfoINSTANCE = FfiConverterSequenceRheaReadOnlyPartInfo{}

func (c FfiConverterSequenceRheaReadOnlyPartInfo) Lift(rb RustBufferI) []RheaReadOnlyPartInfo {
	return LiftFromRustBuffer[[]RheaReadOnlyPartInfo](c, rb)
}

func (c FfiConverterSequenceRheaReadOnlyPartInfo) Read(reader io.Reader) []RheaReadOnlyPartInfo {
	length := readInt32(reader)
	if length == 0 {
		return nil
	}
	result := make([]RheaReadOnlyPartInfo, 0, length)
	for i := int32(0); i < length; i++ {
		result = append(result, FfiConverterRheaReadOnlyPartInfoINSTANCE.Read(reader))
	}
	return result
}

func (c FfiConverterSequenceRheaReadOnlyPartInfo) Lower(value []RheaReadOnlyPartInfo) C.RustBuffer {
	return LowerIntoRustBuffer[[]RheaReadOnlyPartInfo](c, value)
}

func (c FfiConverterSequenceRheaReadOnlyPartInfo) LowerExternal(value []RheaReadOnlyPartInfo) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[[]RheaReadOnlyPartInfo](c, value))
}

func (c FfiConverterSequenceRheaReadOnlyPartInfo) Write(writer io.Writer, value []RheaReadOnlyPartInfo) {
	if len(value) > math.MaxInt32 {
		panic("[]RheaReadOnlyPartInfo is too large to fit into Int32")
	}

	writeInt32(writer, int32(len(value)))
	for _, item := range value {
		FfiConverterRheaReadOnlyPartInfoINSTANCE.Write(writer, item)
	}
}

type FfiDestroyerSequenceRheaReadOnlyPartInfo struct{}

func (FfiDestroyerSequenceRheaReadOnlyPartInfo) Destroy(sequence []RheaReadOnlyPartInfo) {
	for _, value := range sequence {
		FfiDestroyerRheaReadOnlyPartInfo{}.Destroy(value)
	}
}

type FfiConverterSequenceRheaReplicaHealth struct{}

var FfiConverterSequenceRheaReplicaHealthINSTANCE = FfiConverterSequenceRheaReplicaHealth{}

func (c FfiConverterSequenceRheaReplicaHealth) Lift(rb RustBufferI) []RheaReplicaHealth {
	return LiftFromRustBuffer[[]RheaReplicaHealth](c, rb)
}

func (c FfiConverterSequenceRheaReplicaHealth) Read(reader io.Reader) []RheaReplicaHealth {
	length := readInt32(reader)
	if length == 0 {
		return nil
	}
	result := make([]RheaReplicaHealth, 0, length)
	for i := int32(0); i < length; i++ {
		result = append(result, FfiConverterRheaReplicaHealthINSTANCE.Read(reader))
	}
	return result
}

func (c FfiConverterSequenceRheaReplicaHealth) Lower(value []RheaReplicaHealth) C.RustBuffer {
	return LowerIntoRustBuffer[[]RheaReplicaHealth](c, value)
}

func (c FfiConverterSequenceRheaReplicaHealth) LowerExternal(value []RheaReplicaHealth) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[[]RheaReplicaHealth](c, value))
}

func (c FfiConverterSequenceRheaReplicaHealth) Write(writer io.Writer, value []RheaReplicaHealth) {
	if len(value) > math.MaxInt32 {
		panic("[]RheaReplicaHealth is too large to fit into Int32")
	}

	writeInt32(writer, int32(len(value)))
	for _, item := range value {
		FfiConverterRheaReplicaHealthINSTANCE.Write(writer, item)
	}
}

type FfiDestroyerSequenceRheaReplicaHealth struct{}

func (FfiDestroyerSequenceRheaReplicaHealth) Destroy(sequence []RheaReplicaHealth) {
	for _, value := range sequence {
		FfiDestroyerRheaReplicaHealth{}.Destroy(value)
	}
}

type FfiConverterSequenceRheaStepResult struct{}

var FfiConverterSequenceRheaStepResultINSTANCE = FfiConverterSequenceRheaStepResult{}

func (c FfiConverterSequenceRheaStepResult) Lift(rb RustBufferI) []RheaStepResult {
	return LiftFromRustBuffer[[]RheaStepResult](c, rb)
}

func (c FfiConverterSequenceRheaStepResult) Read(reader io.Reader) []RheaStepResult {
	length := readInt32(reader)
	if length == 0 {
		return nil
	}
	result := make([]RheaStepResult, 0, length)
	for i := int32(0); i < length; i++ {
		result = append(result, FfiConverterRheaStepResultINSTANCE.Read(reader))
	}
	return result
}

func (c FfiConverterSequenceRheaStepResult) Lower(value []RheaStepResult) C.RustBuffer {
	return LowerIntoRustBuffer[[]RheaStepResult](c, value)
}

func (c FfiConverterSequenceRheaStepResult) LowerExternal(value []RheaStepResult) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[[]RheaStepResult](c, value))
}

func (c FfiConverterSequenceRheaStepResult) Write(writer io.Writer, value []RheaStepResult) {
	if len(value) > math.MaxInt32 {
		panic("[]RheaStepResult is too large to fit into Int32")
	}

	writeInt32(writer, int32(len(value)))
	for _, item := range value {
		FfiConverterRheaStepResultINSTANCE.Write(writer, item)
	}
}

type FfiDestroyerSequenceRheaStepResult struct{}

func (FfiDestroyerSequenceRheaStepResult) Destroy(sequence []RheaStepResult) {
	for _, value := range sequence {
		FfiDestroyerRheaStepResult{}.Destroy(value)
	}
}
