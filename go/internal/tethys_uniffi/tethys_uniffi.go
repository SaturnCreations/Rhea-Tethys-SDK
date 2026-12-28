package tethys_uniffi

// #include <tethys_uniffi.h>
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
		C.ffi_tethys_uniffi_rustbuffer_free(cb.inner, status)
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
		return C.ffi_tethys_uniffi_rustbuffer_from_bytes(foreign, status)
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
		return C.ffi_tethys_uniffi_uniffi_contract_version()
	})
	if bindingsContractVersion != int(scaffoldingContractVersion) {
		// If this happens try cleaning and rebuilding your project
		panic("tethys_uniffi: UniFFI contract version mismatch")
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_tethys_uniffi_checksum_method_tethysclient_close()
		})
		if checksum != 40901 {
			// If this happens try cleaning and rebuilding your project
			panic("tethys_uniffi: uniffi_tethys_uniffi_checksum_method_tethysclient_close: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_tethys_uniffi_checksum_method_tethysclient_execute()
		})
		if checksum != 27984 {
			// If this happens try cleaning and rebuilding your project
			panic("tethys_uniffi: uniffi_tethys_uniffi_checksum_method_tethysclient_execute: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_tethys_uniffi_checksum_method_tethysclient_execute_batch()
		})
		if checksum != 18186 {
			// If this happens try cleaning and rebuilding your project
			panic("tethys_uniffi: uniffi_tethys_uniffi_checksum_method_tethysclient_execute_batch: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_tethys_uniffi_checksum_method_tethysclient_execute_batch_json()
		})
		if checksum != 56107 {
			// If this happens try cleaning and rebuilding your project
			panic("tethys_uniffi: uniffi_tethys_uniffi_checksum_method_tethysclient_execute_batch_json: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_tethys_uniffi_checksum_method_tethysclient_execute_json()
		})
		if checksum != 40111 {
			// If this happens try cleaning and rebuilding your project
			panic("tethys_uniffi: uniffi_tethys_uniffi_checksum_method_tethysclient_execute_json: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_tethys_uniffi_checksum_method_tethysclient_health()
		})
		if checksum != 44844 {
			// If this happens try cleaning and rebuilding your project
			panic("tethys_uniffi: uniffi_tethys_uniffi_checksum_method_tethysclient_health: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_tethys_uniffi_checksum_method_tethysclient_ping_us()
		})
		if checksum != 9477 {
			// If this happens try cleaning and rebuilding your project
			panic("tethys_uniffi: uniffi_tethys_uniffi_checksum_method_tethysclient_ping_us: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_tethys_uniffi_checksum_method_tethysclient_pool_stats()
		})
		if checksum != 27944 {
			// If this happens try cleaning and rebuilding your project
			panic("tethys_uniffi: uniffi_tethys_uniffi_checksum_method_tethysclient_pool_stats: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_tethys_uniffi_checksum_method_tethysclient_query_tsl()
		})
		if checksum != 55919 {
			// If this happens try cleaning and rebuilding your project
			panic("tethys_uniffi: uniffi_tethys_uniffi_checksum_method_tethysclient_query_tsl: UniFFI API checksum mismatch")
		}
	}
	{
		checksum := rustCall(func(_uniffiStatus *C.RustCallStatus) C.uint16_t {
			return C.uniffi_tethys_uniffi_checksum_constructor_tethysclient_connect()
		})
		if checksum != 46704 {
			// If this happens try cleaning and rebuilding your project
			panic("tethys_uniffi: uniffi_tethys_uniffi_checksum_constructor_tethysclient_connect: UniFFI API checksum mismatch")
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

// Thread-safe, pooled client for Tethys over mandatory TLS 1.3.
type TethysClientInterface interface {
	// Gracefully closes idle connections and stops the background heartbeat task.
	Close() error
	// Parses, validates locally, and atomically executes a TSL script.
	Execute(tsl string) (TethysBatchResult, error)
	// Parses and atomically executes multiple TSL statements in written order as one transaction.
	ExecuteBatch(statements []string) (TethysBatchResult, error)
	// Executes multiple TSL statements atomically and returns the result serialized as JSON.
	ExecuteBatchJson(statements []string) (string, error)
	// Executes a TSL script and returns the structured batch result serialized as JSON.
	ExecuteJson(tsl string) (string, error)
	// Fetches the server runtime, storage, and replication health snapshot.
	Health() (TethysServerHealth, error)
	// Sends a heartbeat ping and returns round-trip latency in microseconds.
	PingUs() (uint64, error)
	// Returns a snapshot of live and idle connection counts.
	PoolStats() TethysPoolStats
	// Executes a TSL script containing a `project` statement and returns its paginated rows.
	QueryTsl(tsl string) (TethysQueryPage, error)
}

// Thread-safe, pooled client for Tethys over mandatory TLS 1.3.
type TethysClient struct {
	ffiObject FfiObject
}

// Connects to the configured Tethys server(s), warms up the internal pool, and starts
// automatic heartbeats.
func TethysClientConnect(config TethysConfig) (*TethysClient, error) {
	_uniffiRV, _uniffiErr := rustCallWithError[*TethysError](FfiConverterTethysError{}, func(_uniffiStatus *C.RustCallStatus) C.uint64_t {
		return C.uniffi_tethys_uniffi_fn_constructor_tethysclient_connect(FfiConverterTethysConfigINSTANCE.Lower(config), _uniffiStatus)
	})
	if _uniffiErr != nil {
		var _uniffiDefaultValue *TethysClient
		return _uniffiDefaultValue, _uniffiErr
	} else {
		return FfiConverterTethysClientINSTANCE.Lift(_uniffiRV), nil
	}
}

// Gracefully closes idle connections and stops the background heartbeat task.
func (_self *TethysClient) Close() error {
	_pointer := _self.ffiObject.incrementPointer("*TethysClient")
	defer _self.ffiObject.decrementPointer()
	_, _uniffiErr := rustCallWithError[*TethysError](FfiConverterTethysError{}, func(_uniffiStatus *C.RustCallStatus) bool {
		C.uniffi_tethys_uniffi_fn_method_tethysclient_close(
			_pointer, _uniffiStatus)
		return false
	})
	return _uniffiErr.AsError()
}

// Parses, validates locally, and atomically executes a TSL script.
func (_self *TethysClient) Execute(tsl string) (TethysBatchResult, error) {
	_pointer := _self.ffiObject.incrementPointer("*TethysClient")
	defer _self.ffiObject.decrementPointer()
	_uniffiRV, _uniffiErr := rustCallWithError[*TethysError](FfiConverterTethysError{}, func(_uniffiStatus *C.RustCallStatus) RustBufferI {
		return GoRustBuffer{
			inner: C.uniffi_tethys_uniffi_fn_method_tethysclient_execute(
				_pointer, FfiConverterStringINSTANCE.Lower(tsl), _uniffiStatus),
		}
	})
	if _uniffiErr != nil {
		var _uniffiDefaultValue TethysBatchResult
		return _uniffiDefaultValue, _uniffiErr
	} else {
		return FfiConverterTethysBatchResultINSTANCE.Lift(_uniffiRV), nil
	}
}

// Parses and atomically executes multiple TSL statements in written order as one transaction.
func (_self *TethysClient) ExecuteBatch(statements []string) (TethysBatchResult, error) {
	_pointer := _self.ffiObject.incrementPointer("*TethysClient")
	defer _self.ffiObject.decrementPointer()
	_uniffiRV, _uniffiErr := rustCallWithError[*TethysError](FfiConverterTethysError{}, func(_uniffiStatus *C.RustCallStatus) RustBufferI {
		return GoRustBuffer{
			inner: C.uniffi_tethys_uniffi_fn_method_tethysclient_execute_batch(
				_pointer, FfiConverterSequenceStringINSTANCE.Lower(statements), _uniffiStatus),
		}
	})
	if _uniffiErr != nil {
		var _uniffiDefaultValue TethysBatchResult
		return _uniffiDefaultValue, _uniffiErr
	} else {
		return FfiConverterTethysBatchResultINSTANCE.Lift(_uniffiRV), nil
	}
}

// Executes multiple TSL statements atomically and returns the result serialized as JSON.
func (_self *TethysClient) ExecuteBatchJson(statements []string) (string, error) {
	_pointer := _self.ffiObject.incrementPointer("*TethysClient")
	defer _self.ffiObject.decrementPointer()
	_uniffiRV, _uniffiErr := rustCallWithError[*TethysError](FfiConverterTethysError{}, func(_uniffiStatus *C.RustCallStatus) RustBufferI {
		return GoRustBuffer{
			inner: C.uniffi_tethys_uniffi_fn_method_tethysclient_execute_batch_json(
				_pointer, FfiConverterSequenceStringINSTANCE.Lower(statements), _uniffiStatus),
		}
	})
	if _uniffiErr != nil {
		var _uniffiDefaultValue string
		return _uniffiDefaultValue, _uniffiErr
	} else {
		return FfiConverterStringINSTANCE.Lift(_uniffiRV), nil
	}
}

// Executes a TSL script and returns the structured batch result serialized as JSON.
func (_self *TethysClient) ExecuteJson(tsl string) (string, error) {
	_pointer := _self.ffiObject.incrementPointer("*TethysClient")
	defer _self.ffiObject.decrementPointer()
	_uniffiRV, _uniffiErr := rustCallWithError[*TethysError](FfiConverterTethysError{}, func(_uniffiStatus *C.RustCallStatus) RustBufferI {
		return GoRustBuffer{
			inner: C.uniffi_tethys_uniffi_fn_method_tethysclient_execute_json(
				_pointer, FfiConverterStringINSTANCE.Lower(tsl), _uniffiStatus),
		}
	})
	if _uniffiErr != nil {
		var _uniffiDefaultValue string
		return _uniffiDefaultValue, _uniffiErr
	} else {
		return FfiConverterStringINSTANCE.Lift(_uniffiRV), nil
	}
}

// Fetches the server runtime, storage, and replication health snapshot.
func (_self *TethysClient) Health() (TethysServerHealth, error) {
	_pointer := _self.ffiObject.incrementPointer("*TethysClient")
	defer _self.ffiObject.decrementPointer()
	_uniffiRV, _uniffiErr := rustCallWithError[*TethysError](FfiConverterTethysError{}, func(_uniffiStatus *C.RustCallStatus) RustBufferI {
		return GoRustBuffer{
			inner: C.uniffi_tethys_uniffi_fn_method_tethysclient_health(
				_pointer, _uniffiStatus),
		}
	})
	if _uniffiErr != nil {
		var _uniffiDefaultValue TethysServerHealth
		return _uniffiDefaultValue, _uniffiErr
	} else {
		return FfiConverterTethysServerHealthINSTANCE.Lift(_uniffiRV), nil
	}
}

// Sends a heartbeat ping and returns round-trip latency in microseconds.
func (_self *TethysClient) PingUs() (uint64, error) {
	_pointer := _self.ffiObject.incrementPointer("*TethysClient")
	defer _self.ffiObject.decrementPointer()
	_uniffiRV, _uniffiErr := rustCallWithError[*TethysError](FfiConverterTethysError{}, func(_uniffiStatus *C.RustCallStatus) C.uint64_t {
		return C.uniffi_tethys_uniffi_fn_method_tethysclient_ping_us(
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
func (_self *TethysClient) PoolStats() TethysPoolStats {
	_pointer := _self.ffiObject.incrementPointer("*TethysClient")
	defer _self.ffiObject.decrementPointer()
	return FfiConverterTethysPoolStatsINSTANCE.Lift(rustCall(func(_uniffiStatus *C.RustCallStatus) RustBufferI {
		return GoRustBuffer{
			inner: C.uniffi_tethys_uniffi_fn_method_tethysclient_pool_stats(
				_pointer, _uniffiStatus),
		}
	}))
}

// Executes a TSL script containing a `project` statement and returns its paginated rows.
func (_self *TethysClient) QueryTsl(tsl string) (TethysQueryPage, error) {
	_pointer := _self.ffiObject.incrementPointer("*TethysClient")
	defer _self.ffiObject.decrementPointer()
	_uniffiRV, _uniffiErr := rustCallWithError[*TethysError](FfiConverterTethysError{}, func(_uniffiStatus *C.RustCallStatus) RustBufferI {
		return GoRustBuffer{
			inner: C.uniffi_tethys_uniffi_fn_method_tethysclient_query_tsl(
				_pointer, FfiConverterStringINSTANCE.Lower(tsl), _uniffiStatus),
		}
	})
	if _uniffiErr != nil {
		var _uniffiDefaultValue TethysQueryPage
		return _uniffiDefaultValue, _uniffiErr
	} else {
		return FfiConverterTethysQueryPageINSTANCE.Lift(_uniffiRV), nil
	}
}
func (object *TethysClient) Destroy() {
	runtime.SetFinalizer(object, nil)
	object.ffiObject.destroy()
}

type FfiConverterTethysClient struct{}

var FfiConverterTethysClientINSTANCE = FfiConverterTethysClient{}

func (c FfiConverterTethysClient) Lift(handle C.uint64_t) *TethysClient {
	result := &TethysClient{
		newFfiObject(
			handle,
			func(handle C.uint64_t, status *C.RustCallStatus) C.uint64_t {
				return C.uniffi_tethys_uniffi_fn_clone_tethysclient(handle, status)
			},
			func(handle C.uint64_t, status *C.RustCallStatus) {
				C.uniffi_tethys_uniffi_fn_free_tethysclient(handle, status)
			},
		),
	}
	runtime.SetFinalizer(result, (*TethysClient).Destroy)
	return result
}

func (c FfiConverterTethysClient) Read(reader io.Reader) *TethysClient {
	return c.Lift(C.uint64_t(readUint64(reader)))
}

func (c FfiConverterTethysClient) Lower(value *TethysClient) C.uint64_t {
	// TODO: this is bad - all synchronization from ObjectRuntime.go is discarded here,
	// because the handle will be decremented immediately after this function returns,
	// and someone will be left holding onto a non-locked handle.
	handle := value.ffiObject.incrementPointer("*TethysClient")
	defer value.ffiObject.decrementPointer()
	return handle
}

func (c FfiConverterTethysClient) Write(writer io.Writer, value *TethysClient) {
	writeUint64(writer, uint64(c.Lower(value)))
}

func LiftFromExternalTethysClient(handle uint64) *TethysClient {
	return FfiConverterTethysClientINSTANCE.Lift(C.uint64_t(handle))
}

func LowerToExternalTethysClient(value *TethysClient) uint64 {
	return uint64(FfiConverterTethysClientINSTANCE.Lower(value))
}

type FfiDestroyerTethysClient struct{}

func (_ FfiDestroyerTethysClient) Destroy(value *TethysClient) {
	value.Destroy()
}

type TethysBatchResult struct {
	Steps []TethysStepResult
}

func (r *TethysBatchResult) Destroy() {
	FfiDestroyerSequenceTethysStepResult{}.Destroy(r.Steps)
}

type FfiConverterTethysBatchResult struct{}

var FfiConverterTethysBatchResultINSTANCE = FfiConverterTethysBatchResult{}

func (c FfiConverterTethysBatchResult) Lift(rb RustBufferI) TethysBatchResult {
	return LiftFromRustBuffer[TethysBatchResult](c, rb)
}

func (c FfiConverterTethysBatchResult) Read(reader io.Reader) TethysBatchResult {
	return TethysBatchResult{
		FfiConverterSequenceTethysStepResultINSTANCE.Read(reader),
	}
}

func (c FfiConverterTethysBatchResult) Lower(value TethysBatchResult) C.RustBuffer {
	return LowerIntoRustBuffer[TethysBatchResult](c, value)
}

func (c FfiConverterTethysBatchResult) LowerExternal(value TethysBatchResult) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[TethysBatchResult](c, value))
}

func (c FfiConverterTethysBatchResult) Write(writer io.Writer, value TethysBatchResult) {
	FfiConverterSequenceTethysStepResultINSTANCE.Write(writer, value.Steps)
}

type FfiDestroyerTethysBatchResult struct{}

func (_ FfiDestroyerTethysBatchResult) Destroy(value TethysBatchResult) {
	value.Destroy()
}

type TethysConfig struct {
	Addr                string
	ServerPubkeyHex     string
	ExtraEndpoints      []TethysEndpoint
	CaPem               *string
	CaPemFile           *string
	ServerName          *string
	DefaultNamespace    *string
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

func (r *TethysConfig) Destroy() {
	FfiDestroyerString{}.Destroy(r.Addr)
	FfiDestroyerString{}.Destroy(r.ServerPubkeyHex)
	FfiDestroyerSequenceTethysEndpoint{}.Destroy(r.ExtraEndpoints)
	FfiDestroyerOptionalString{}.Destroy(r.CaPem)
	FfiDestroyerOptionalString{}.Destroy(r.CaPemFile)
	FfiDestroyerOptionalString{}.Destroy(r.ServerName)
	FfiDestroyerOptionalString{}.Destroy(r.DefaultNamespace)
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

type FfiConverterTethysConfig struct{}

var FfiConverterTethysConfigINSTANCE = FfiConverterTethysConfig{}

func (c FfiConverterTethysConfig) Lift(rb RustBufferI) TethysConfig {
	return LiftFromRustBuffer[TethysConfig](c, rb)
}

func (c FfiConverterTethysConfig) Read(reader io.Reader) TethysConfig {
	return TethysConfig{
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterSequenceTethysEndpointINSTANCE.Read(reader),
		FfiConverterOptionalStringINSTANCE.Read(reader),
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

func (c FfiConverterTethysConfig) Lower(value TethysConfig) C.RustBuffer {
	return LowerIntoRustBuffer[TethysConfig](c, value)
}

func (c FfiConverterTethysConfig) LowerExternal(value TethysConfig) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[TethysConfig](c, value))
}

func (c FfiConverterTethysConfig) Write(writer io.Writer, value TethysConfig) {
	FfiConverterStringINSTANCE.Write(writer, value.Addr)
	FfiConverterStringINSTANCE.Write(writer, value.ServerPubkeyHex)
	FfiConverterSequenceTethysEndpointINSTANCE.Write(writer, value.ExtraEndpoints)
	FfiConverterOptionalStringINSTANCE.Write(writer, value.CaPem)
	FfiConverterOptionalStringINSTANCE.Write(writer, value.CaPemFile)
	FfiConverterOptionalStringINSTANCE.Write(writer, value.ServerName)
	FfiConverterOptionalStringINSTANCE.Write(writer, value.DefaultNamespace)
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

type FfiDestroyerTethysConfig struct{}

func (_ FfiDestroyerTethysConfig) Destroy(value TethysConfig) {
	value.Destroy()
}

type TethysEndpoint struct {
	Addr            string
	ServerPubkeyHex string
	ServerName      *string
}

func (r *TethysEndpoint) Destroy() {
	FfiDestroyerString{}.Destroy(r.Addr)
	FfiDestroyerString{}.Destroy(r.ServerPubkeyHex)
	FfiDestroyerOptionalString{}.Destroy(r.ServerName)
}

type FfiConverterTethysEndpoint struct{}

var FfiConverterTethysEndpointINSTANCE = FfiConverterTethysEndpoint{}

func (c FfiConverterTethysEndpoint) Lift(rb RustBufferI) TethysEndpoint {
	return LiftFromRustBuffer[TethysEndpoint](c, rb)
}

func (c FfiConverterTethysEndpoint) Read(reader io.Reader) TethysEndpoint {
	return TethysEndpoint{
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterOptionalStringINSTANCE.Read(reader),
	}
}

func (c FfiConverterTethysEndpoint) Lower(value TethysEndpoint) C.RustBuffer {
	return LowerIntoRustBuffer[TethysEndpoint](c, value)
}

func (c FfiConverterTethysEndpoint) LowerExternal(value TethysEndpoint) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[TethysEndpoint](c, value))
}

func (c FfiConverterTethysEndpoint) Write(writer io.Writer, value TethysEndpoint) {
	FfiConverterStringINSTANCE.Write(writer, value.Addr)
	FfiConverterStringINSTANCE.Write(writer, value.ServerPubkeyHex)
	FfiConverterOptionalStringINSTANCE.Write(writer, value.ServerName)
}

type FfiDestroyerTethysEndpoint struct{}

func (_ FfiDestroyerTethysEndpoint) Destroy(value TethysEndpoint) {
	value.Destroy()
}

type TethysEngineHealth struct {
	LastCommit        uint64
	FlushedCommit     uint64
	MemoryLimitBytes  uint64
	TableMemoryBytes  uint64
	CacheBytes        uint64
	CacheHits         uint64
	CacheMisses       uint64
	Files             []uint64
	FileBytes         uint64
	LogBytes          uint64
	LogGroups         uint64
	LogCommits        uint64
	LogRecordsDamaged uint64
	Merges            uint64
	MergedBytes       uint64
}

func (r *TethysEngineHealth) Destroy() {
	FfiDestroyerUint64{}.Destroy(r.LastCommit)
	FfiDestroyerUint64{}.Destroy(r.FlushedCommit)
	FfiDestroyerUint64{}.Destroy(r.MemoryLimitBytes)
	FfiDestroyerUint64{}.Destroy(r.TableMemoryBytes)
	FfiDestroyerUint64{}.Destroy(r.CacheBytes)
	FfiDestroyerUint64{}.Destroy(r.CacheHits)
	FfiDestroyerUint64{}.Destroy(r.CacheMisses)
	FfiDestroyerSequenceUint64{}.Destroy(r.Files)
	FfiDestroyerUint64{}.Destroy(r.FileBytes)
	FfiDestroyerUint64{}.Destroy(r.LogBytes)
	FfiDestroyerUint64{}.Destroy(r.LogGroups)
	FfiDestroyerUint64{}.Destroy(r.LogCommits)
	FfiDestroyerUint64{}.Destroy(r.LogRecordsDamaged)
	FfiDestroyerUint64{}.Destroy(r.Merges)
	FfiDestroyerUint64{}.Destroy(r.MergedBytes)
}

type FfiConverterTethysEngineHealth struct{}

var FfiConverterTethysEngineHealthINSTANCE = FfiConverterTethysEngineHealth{}

func (c FfiConverterTethysEngineHealth) Lift(rb RustBufferI) TethysEngineHealth {
	return LiftFromRustBuffer[TethysEngineHealth](c, rb)
}

func (c FfiConverterTethysEngineHealth) Read(reader io.Reader) TethysEngineHealth {
	return TethysEngineHealth{
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterSequenceUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
	}
}

func (c FfiConverterTethysEngineHealth) Lower(value TethysEngineHealth) C.RustBuffer {
	return LowerIntoRustBuffer[TethysEngineHealth](c, value)
}

func (c FfiConverterTethysEngineHealth) LowerExternal(value TethysEngineHealth) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[TethysEngineHealth](c, value))
}

func (c FfiConverterTethysEngineHealth) Write(writer io.Writer, value TethysEngineHealth) {
	FfiConverterUint64INSTANCE.Write(writer, value.LastCommit)
	FfiConverterUint64INSTANCE.Write(writer, value.FlushedCommit)
	FfiConverterUint64INSTANCE.Write(writer, value.MemoryLimitBytes)
	FfiConverterUint64INSTANCE.Write(writer, value.TableMemoryBytes)
	FfiConverterUint64INSTANCE.Write(writer, value.CacheBytes)
	FfiConverterUint64INSTANCE.Write(writer, value.CacheHits)
	FfiConverterUint64INSTANCE.Write(writer, value.CacheMisses)
	FfiConverterSequenceUint64INSTANCE.Write(writer, value.Files)
	FfiConverterUint64INSTANCE.Write(writer, value.FileBytes)
	FfiConverterUint64INSTANCE.Write(writer, value.LogBytes)
	FfiConverterUint64INSTANCE.Write(writer, value.LogGroups)
	FfiConverterUint64INSTANCE.Write(writer, value.LogCommits)
	FfiConverterUint64INSTANCE.Write(writer, value.LogRecordsDamaged)
	FfiConverterUint64INSTANCE.Write(writer, value.Merges)
	FfiConverterUint64INSTANCE.Write(writer, value.MergedBytes)
}

type FfiDestroyerTethysEngineHealth struct{}

func (_ FfiDestroyerTethysEngineHealth) Destroy(value TethysEngineHealth) {
	value.Destroy()
}

type TethysErrorLocation struct {
	Line    uint32
	Column  uint32
	Length  uint32
	Snippet *string
}

func (r *TethysErrorLocation) Destroy() {
	FfiDestroyerUint32{}.Destroy(r.Line)
	FfiDestroyerUint32{}.Destroy(r.Column)
	FfiDestroyerUint32{}.Destroy(r.Length)
	FfiDestroyerOptionalString{}.Destroy(r.Snippet)
}

type FfiConverterTethysErrorLocation struct{}

var FfiConverterTethysErrorLocationINSTANCE = FfiConverterTethysErrorLocation{}

func (c FfiConverterTethysErrorLocation) Lift(rb RustBufferI) TethysErrorLocation {
	return LiftFromRustBuffer[TethysErrorLocation](c, rb)
}

func (c FfiConverterTethysErrorLocation) Read(reader io.Reader) TethysErrorLocation {
	return TethysErrorLocation{
		FfiConverterUint32INSTANCE.Read(reader),
		FfiConverterUint32INSTANCE.Read(reader),
		FfiConverterUint32INSTANCE.Read(reader),
		FfiConverterOptionalStringINSTANCE.Read(reader),
	}
}

func (c FfiConverterTethysErrorLocation) Lower(value TethysErrorLocation) C.RustBuffer {
	return LowerIntoRustBuffer[TethysErrorLocation](c, value)
}

func (c FfiConverterTethysErrorLocation) LowerExternal(value TethysErrorLocation) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[TethysErrorLocation](c, value))
}

func (c FfiConverterTethysErrorLocation) Write(writer io.Writer, value TethysErrorLocation) {
	FfiConverterUint32INSTANCE.Write(writer, value.Line)
	FfiConverterUint32INSTANCE.Write(writer, value.Column)
	FfiConverterUint32INSTANCE.Write(writer, value.Length)
	FfiConverterOptionalStringINSTANCE.Write(writer, value.Snippet)
}

type FfiDestroyerTethysErrorLocation struct{}

func (_ FfiDestroyerTethysErrorLocation) Destroy(value TethysErrorLocation) {
	value.Destroy()
}

type TethysPoolHealth struct {
	Name                 string
	QueueCapacity        uint64
	InFlight             uint64
	CompletedOps         uint64
	RejectedBackpressure uint64
	PanicsCaught         uint64
}

func (r *TethysPoolHealth) Destroy() {
	FfiDestroyerString{}.Destroy(r.Name)
	FfiDestroyerUint64{}.Destroy(r.QueueCapacity)
	FfiDestroyerUint64{}.Destroy(r.InFlight)
	FfiDestroyerUint64{}.Destroy(r.CompletedOps)
	FfiDestroyerUint64{}.Destroy(r.RejectedBackpressure)
	FfiDestroyerUint64{}.Destroy(r.PanicsCaught)
}

type FfiConverterTethysPoolHealth struct{}

var FfiConverterTethysPoolHealthINSTANCE = FfiConverterTethysPoolHealth{}

func (c FfiConverterTethysPoolHealth) Lift(rb RustBufferI) TethysPoolHealth {
	return LiftFromRustBuffer[TethysPoolHealth](c, rb)
}

func (c FfiConverterTethysPoolHealth) Read(reader io.Reader) TethysPoolHealth {
	return TethysPoolHealth{
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
	}
}

func (c FfiConverterTethysPoolHealth) Lower(value TethysPoolHealth) C.RustBuffer {
	return LowerIntoRustBuffer[TethysPoolHealth](c, value)
}

func (c FfiConverterTethysPoolHealth) LowerExternal(value TethysPoolHealth) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[TethysPoolHealth](c, value))
}

func (c FfiConverterTethysPoolHealth) Write(writer io.Writer, value TethysPoolHealth) {
	FfiConverterStringINSTANCE.Write(writer, value.Name)
	FfiConverterUint64INSTANCE.Write(writer, value.QueueCapacity)
	FfiConverterUint64INSTANCE.Write(writer, value.InFlight)
	FfiConverterUint64INSTANCE.Write(writer, value.CompletedOps)
	FfiConverterUint64INSTANCE.Write(writer, value.RejectedBackpressure)
	FfiConverterUint64INSTANCE.Write(writer, value.PanicsCaught)
}

type FfiDestroyerTethysPoolHealth struct{}

func (_ FfiDestroyerTethysPoolHealth) Destroy(value TethysPoolHealth) {
	value.Destroy()
}

type TethysPoolStats struct {
	LiveConnections uint64
	IdleConnections uint64
	MinConnections  uint64
	MaxConnections  uint64
}

func (r *TethysPoolStats) Destroy() {
	FfiDestroyerUint64{}.Destroy(r.LiveConnections)
	FfiDestroyerUint64{}.Destroy(r.IdleConnections)
	FfiDestroyerUint64{}.Destroy(r.MinConnections)
	FfiDestroyerUint64{}.Destroy(r.MaxConnections)
}

type FfiConverterTethysPoolStats struct{}

var FfiConverterTethysPoolStatsINSTANCE = FfiConverterTethysPoolStats{}

func (c FfiConverterTethysPoolStats) Lift(rb RustBufferI) TethysPoolStats {
	return LiftFromRustBuffer[TethysPoolStats](c, rb)
}

func (c FfiConverterTethysPoolStats) Read(reader io.Reader) TethysPoolStats {
	return TethysPoolStats{
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
	}
}

func (c FfiConverterTethysPoolStats) Lower(value TethysPoolStats) C.RustBuffer {
	return LowerIntoRustBuffer[TethysPoolStats](c, value)
}

func (c FfiConverterTethysPoolStats) LowerExternal(value TethysPoolStats) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[TethysPoolStats](c, value))
}

func (c FfiConverterTethysPoolStats) Write(writer io.Writer, value TethysPoolStats) {
	FfiConverterUint64INSTANCE.Write(writer, value.LiveConnections)
	FfiConverterUint64INSTANCE.Write(writer, value.IdleConnections)
	FfiConverterUint64INSTANCE.Write(writer, value.MinConnections)
	FfiConverterUint64INSTANCE.Write(writer, value.MaxConnections)
}

type FfiDestroyerTethysPoolStats struct{}

func (_ FfiDestroyerTethysPoolStats) Destroy(value TethysPoolStats) {
	value.Destroy()
}

type TethysQuarantinedInfo struct {
	Table *string
	What  string
	From  string
	To    string
	Found string
}

func (r *TethysQuarantinedInfo) Destroy() {
	FfiDestroyerOptionalString{}.Destroy(r.Table)
	FfiDestroyerString{}.Destroy(r.What)
	FfiDestroyerString{}.Destroy(r.From)
	FfiDestroyerString{}.Destroy(r.To)
	FfiDestroyerString{}.Destroy(r.Found)
}

type FfiConverterTethysQuarantinedInfo struct{}

var FfiConverterTethysQuarantinedInfoINSTANCE = FfiConverterTethysQuarantinedInfo{}

func (c FfiConverterTethysQuarantinedInfo) Lift(rb RustBufferI) TethysQuarantinedInfo {
	return LiftFromRustBuffer[TethysQuarantinedInfo](c, rb)
}

func (c FfiConverterTethysQuarantinedInfo) Read(reader io.Reader) TethysQuarantinedInfo {
	return TethysQuarantinedInfo{
		FfiConverterOptionalStringINSTANCE.Read(reader),
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterStringINSTANCE.Read(reader),
	}
}

func (c FfiConverterTethysQuarantinedInfo) Lower(value TethysQuarantinedInfo) C.RustBuffer {
	return LowerIntoRustBuffer[TethysQuarantinedInfo](c, value)
}

func (c FfiConverterTethysQuarantinedInfo) LowerExternal(value TethysQuarantinedInfo) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[TethysQuarantinedInfo](c, value))
}

func (c FfiConverterTethysQuarantinedInfo) Write(writer io.Writer, value TethysQuarantinedInfo) {
	FfiConverterOptionalStringINSTANCE.Write(writer, value.Table)
	FfiConverterStringINSTANCE.Write(writer, value.What)
	FfiConverterStringINSTANCE.Write(writer, value.From)
	FfiConverterStringINSTANCE.Write(writer, value.To)
	FfiConverterStringINSTANCE.Write(writer, value.Found)
}

type FfiDestroyerTethysQuarantinedInfo struct{}

func (_ FfiDestroyerTethysQuarantinedInfo) Destroy(value TethysQuarantinedInfo) {
	value.Destroy()
}

type TethysQueryPage struct {
	Table      string
	RowsJson   []string
	NextCursor *string
	Access     string
	Examined   uint64
}

func (r *TethysQueryPage) Destroy() {
	FfiDestroyerString{}.Destroy(r.Table)
	FfiDestroyerSequenceString{}.Destroy(r.RowsJson)
	FfiDestroyerOptionalString{}.Destroy(r.NextCursor)
	FfiDestroyerString{}.Destroy(r.Access)
	FfiDestroyerUint64{}.Destroy(r.Examined)
}

type FfiConverterTethysQueryPage struct{}

var FfiConverterTethysQueryPageINSTANCE = FfiConverterTethysQueryPage{}

func (c FfiConverterTethysQueryPage) Lift(rb RustBufferI) TethysQueryPage {
	return LiftFromRustBuffer[TethysQueryPage](c, rb)
}

func (c FfiConverterTethysQueryPage) Read(reader io.Reader) TethysQueryPage {
	return TethysQueryPage{
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterSequenceStringINSTANCE.Read(reader),
		FfiConverterOptionalStringINSTANCE.Read(reader),
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
	}
}

func (c FfiConverterTethysQueryPage) Lower(value TethysQueryPage) C.RustBuffer {
	return LowerIntoRustBuffer[TethysQueryPage](c, value)
}

func (c FfiConverterTethysQueryPage) LowerExternal(value TethysQueryPage) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[TethysQueryPage](c, value))
}

func (c FfiConverterTethysQueryPage) Write(writer io.Writer, value TethysQueryPage) {
	FfiConverterStringINSTANCE.Write(writer, value.Table)
	FfiConverterSequenceStringINSTANCE.Write(writer, value.RowsJson)
	FfiConverterOptionalStringINSTANCE.Write(writer, value.NextCursor)
	FfiConverterStringINSTANCE.Write(writer, value.Access)
	FfiConverterUint64INSTANCE.Write(writer, value.Examined)
}

type FfiDestroyerTethysQueryPage struct{}

func (_ FfiDestroyerTethysQueryPage) Destroy(value TethysQueryPage) {
	value.Destroy()
}

type TethysReplicaHealth struct {
	Id              string
	ConfirmedCommit uint64
	SeenMsAgo       uint64
}

func (r *TethysReplicaHealth) Destroy() {
	FfiDestroyerString{}.Destroy(r.Id)
	FfiDestroyerUint64{}.Destroy(r.ConfirmedCommit)
	FfiDestroyerUint64{}.Destroy(r.SeenMsAgo)
}

type FfiConverterTethysReplicaHealth struct{}

var FfiConverterTethysReplicaHealthINSTANCE = FfiConverterTethysReplicaHealth{}

func (c FfiConverterTethysReplicaHealth) Lift(rb RustBufferI) TethysReplicaHealth {
	return LiftFromRustBuffer[TethysReplicaHealth](c, rb)
}

func (c FfiConverterTethysReplicaHealth) Read(reader io.Reader) TethysReplicaHealth {
	return TethysReplicaHealth{
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
	}
}

func (c FfiConverterTethysReplicaHealth) Lower(value TethysReplicaHealth) C.RustBuffer {
	return LowerIntoRustBuffer[TethysReplicaHealth](c, value)
}

func (c FfiConverterTethysReplicaHealth) LowerExternal(value TethysReplicaHealth) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[TethysReplicaHealth](c, value))
}

func (c FfiConverterTethysReplicaHealth) Write(writer io.Writer, value TethysReplicaHealth) {
	FfiConverterStringINSTANCE.Write(writer, value.Id)
	FfiConverterUint64INSTANCE.Write(writer, value.ConfirmedCommit)
	FfiConverterUint64INSTANCE.Write(writer, value.SeenMsAgo)
}

type FfiDestroyerTethysReplicaHealth struct{}

func (_ FfiDestroyerTethysReplicaHealth) Destroy(value TethysReplicaHealth) {
	value.Destroy()
}

type TethysReplicationHealth struct {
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
	Replicas      []TethysReplicaHealth
}

func (r *TethysReplicationHealth) Destroy() {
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
	FfiDestroyerSequenceTethysReplicaHealth{}.Destroy(r.Replicas)
}

type FfiConverterTethysReplicationHealth struct{}

var FfiConverterTethysReplicationHealthINSTANCE = FfiConverterTethysReplicationHealth{}

func (c FfiConverterTethysReplicationHealth) Lift(rb RustBufferI) TethysReplicationHealth {
	return LiftFromRustBuffer[TethysReplicationHealth](c, rb)
}

func (c FfiConverterTethysReplicationHealth) Read(reader io.Reader) TethysReplicationHealth {
	return TethysReplicationHealth{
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
		FfiConverterSequenceTethysReplicaHealthINSTANCE.Read(reader),
	}
}

func (c FfiConverterTethysReplicationHealth) Lower(value TethysReplicationHealth) C.RustBuffer {
	return LowerIntoRustBuffer[TethysReplicationHealth](c, value)
}

func (c FfiConverterTethysReplicationHealth) LowerExternal(value TethysReplicationHealth) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[TethysReplicationHealth](c, value))
}

func (c FfiConverterTethysReplicationHealth) Write(writer io.Writer, value TethysReplicationHealth) {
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
	FfiConverterSequenceTethysReplicaHealthINSTANCE.Write(writer, value.Replicas)
}

type FfiDestroyerTethysReplicationHealth struct{}

func (_ FfiDestroyerTethysReplicationHealth) Destroy(value TethysReplicationHealth) {
	value.Destroy()
}

type TethysServerHealth struct {
	Pools       []TethysPoolHealth
	Store       *TethysStoreHealth
	Replication *TethysReplicationHealth
}

func (r *TethysServerHealth) Destroy() {
	FfiDestroyerSequenceTethysPoolHealth{}.Destroy(r.Pools)
	FfiDestroyerOptionalTethysStoreHealth{}.Destroy(r.Store)
	FfiDestroyerOptionalTethysReplicationHealth{}.Destroy(r.Replication)
}

type FfiConverterTethysServerHealth struct{}

var FfiConverterTethysServerHealthINSTANCE = FfiConverterTethysServerHealth{}

func (c FfiConverterTethysServerHealth) Lift(rb RustBufferI) TethysServerHealth {
	return LiftFromRustBuffer[TethysServerHealth](c, rb)
}

func (c FfiConverterTethysServerHealth) Read(reader io.Reader) TethysServerHealth {
	return TethysServerHealth{
		FfiConverterSequenceTethysPoolHealthINSTANCE.Read(reader),
		FfiConverterOptionalTethysStoreHealthINSTANCE.Read(reader),
		FfiConverterOptionalTethysReplicationHealthINSTANCE.Read(reader),
	}
}

func (c FfiConverterTethysServerHealth) Lower(value TethysServerHealth) C.RustBuffer {
	return LowerIntoRustBuffer[TethysServerHealth](c, value)
}

func (c FfiConverterTethysServerHealth) LowerExternal(value TethysServerHealth) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[TethysServerHealth](c, value))
}

func (c FfiConverterTethysServerHealth) Write(writer io.Writer, value TethysServerHealth) {
	FfiConverterSequenceTethysPoolHealthINSTANCE.Write(writer, value.Pools)
	FfiConverterOptionalTethysStoreHealthINSTANCE.Write(writer, value.Store)
	FfiConverterOptionalTethysReplicationHealthINSTANCE.Write(writer, value.Replication)
}

type FfiDestroyerTethysServerHealth struct{}

func (_ FfiDestroyerTethysServerHealth) Destroy(value TethysServerHealth) {
	value.Destroy()
}

type TethysStepResult struct {
	StepIndex  uint32
	Op         string
	DurationUs uint64
	Output     TethysStepOutput
}

func (r *TethysStepResult) Destroy() {
	FfiDestroyerUint32{}.Destroy(r.StepIndex)
	FfiDestroyerString{}.Destroy(r.Op)
	FfiDestroyerUint64{}.Destroy(r.DurationUs)
	FfiDestroyerTethysStepOutput{}.Destroy(r.Output)
}

type FfiConverterTethysStepResult struct{}

var FfiConverterTethysStepResultINSTANCE = FfiConverterTethysStepResult{}

func (c FfiConverterTethysStepResult) Lift(rb RustBufferI) TethysStepResult {
	return LiftFromRustBuffer[TethysStepResult](c, rb)
}

func (c FfiConverterTethysStepResult) Read(reader io.Reader) TethysStepResult {
	return TethysStepResult{
		FfiConverterUint32INSTANCE.Read(reader),
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterTethysStepOutputINSTANCE.Read(reader),
	}
}

func (c FfiConverterTethysStepResult) Lower(value TethysStepResult) C.RustBuffer {
	return LowerIntoRustBuffer[TethysStepResult](c, value)
}

func (c FfiConverterTethysStepResult) LowerExternal(value TethysStepResult) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[TethysStepResult](c, value))
}

func (c FfiConverterTethysStepResult) Write(writer io.Writer, value TethysStepResult) {
	FfiConverterUint32INSTANCE.Write(writer, value.StepIndex)
	FfiConverterStringINSTANCE.Write(writer, value.Op)
	FfiConverterUint64INSTANCE.Write(writer, value.DurationUs)
	FfiConverterTethysStepOutputINSTANCE.Write(writer, value.Output)
}

type FfiDestroyerTethysStepResult struct{}

func (_ FfiDestroyerTethysStepResult) Destroy(value TethysStepResult) {
	value.Destroy()
}

type TethysStoreHealth struct {
	Namespaces  uint64
	Tables      uint64
	TotalRows   uint64
	Writable    bool
	Troubles    []TethysTroubleInfo
	Quarantined []TethysQuarantinedInfo
	Engine      TethysEngineHealth
}

func (r *TethysStoreHealth) Destroy() {
	FfiDestroyerUint64{}.Destroy(r.Namespaces)
	FfiDestroyerUint64{}.Destroy(r.Tables)
	FfiDestroyerUint64{}.Destroy(r.TotalRows)
	FfiDestroyerBool{}.Destroy(r.Writable)
	FfiDestroyerSequenceTethysTroubleInfo{}.Destroy(r.Troubles)
	FfiDestroyerSequenceTethysQuarantinedInfo{}.Destroy(r.Quarantined)
	FfiDestroyerTethysEngineHealth{}.Destroy(r.Engine)
}

type FfiConverterTethysStoreHealth struct{}

var FfiConverterTethysStoreHealthINSTANCE = FfiConverterTethysStoreHealth{}

func (c FfiConverterTethysStoreHealth) Lift(rb RustBufferI) TethysStoreHealth {
	return LiftFromRustBuffer[TethysStoreHealth](c, rb)
}

func (c FfiConverterTethysStoreHealth) Read(reader io.Reader) TethysStoreHealth {
	return TethysStoreHealth{
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterUint64INSTANCE.Read(reader),
		FfiConverterBoolINSTANCE.Read(reader),
		FfiConverterSequenceTethysTroubleInfoINSTANCE.Read(reader),
		FfiConverterSequenceTethysQuarantinedInfoINSTANCE.Read(reader),
		FfiConverterTethysEngineHealthINSTANCE.Read(reader),
	}
}

func (c FfiConverterTethysStoreHealth) Lower(value TethysStoreHealth) C.RustBuffer {
	return LowerIntoRustBuffer[TethysStoreHealth](c, value)
}

func (c FfiConverterTethysStoreHealth) LowerExternal(value TethysStoreHealth) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[TethysStoreHealth](c, value))
}

func (c FfiConverterTethysStoreHealth) Write(writer io.Writer, value TethysStoreHealth) {
	FfiConverterUint64INSTANCE.Write(writer, value.Namespaces)
	FfiConverterUint64INSTANCE.Write(writer, value.Tables)
	FfiConverterUint64INSTANCE.Write(writer, value.TotalRows)
	FfiConverterBoolINSTANCE.Write(writer, value.Writable)
	FfiConverterSequenceTethysTroubleInfoINSTANCE.Write(writer, value.Troubles)
	FfiConverterSequenceTethysQuarantinedInfoINSTANCE.Write(writer, value.Quarantined)
	FfiConverterTethysEngineHealthINSTANCE.Write(writer, value.Engine)
}

type FfiDestroyerTethysStoreHealth struct{}

func (_ FfiDestroyerTethysStoreHealth) Destroy(value TethysStoreHealth) {
	value.Destroy()
}

type TethysTroubleInfo struct {
	Part   string
	Reason string
}

func (r *TethysTroubleInfo) Destroy() {
	FfiDestroyerString{}.Destroy(r.Part)
	FfiDestroyerString{}.Destroy(r.Reason)
}

type FfiConverterTethysTroubleInfo struct{}

var FfiConverterTethysTroubleInfoINSTANCE = FfiConverterTethysTroubleInfo{}

func (c FfiConverterTethysTroubleInfo) Lift(rb RustBufferI) TethysTroubleInfo {
	return LiftFromRustBuffer[TethysTroubleInfo](c, rb)
}

func (c FfiConverterTethysTroubleInfo) Read(reader io.Reader) TethysTroubleInfo {
	return TethysTroubleInfo{
		FfiConverterStringINSTANCE.Read(reader),
		FfiConverterStringINSTANCE.Read(reader),
	}
}

func (c FfiConverterTethysTroubleInfo) Lower(value TethysTroubleInfo) C.RustBuffer {
	return LowerIntoRustBuffer[TethysTroubleInfo](c, value)
}

func (c FfiConverterTethysTroubleInfo) LowerExternal(value TethysTroubleInfo) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[TethysTroubleInfo](c, value))
}

func (c FfiConverterTethysTroubleInfo) Write(writer io.Writer, value TethysTroubleInfo) {
	FfiConverterStringINSTANCE.Write(writer, value.Part)
	FfiConverterStringINSTANCE.Write(writer, value.Reason)
}

type FfiDestroyerTethysTroubleInfo struct{}

func (_ FfiDestroyerTethysTroubleInfo) Destroy(value TethysTroubleInfo) {
	value.Destroy()
}

type TethysError struct {
	err error
}

// Convenience method to turn *TethysError into error
// Avoiding treating nil pointer as non nil error interface
func (err *TethysError) AsError() error {
	if err == nil {
		return nil
	} else {
		return err
	}
}

func (err TethysError) Error() string {
	return fmt.Sprintf("TethysError: %s", err.err.Error())
}

func (err TethysError) Unwrap() error {
	return err.err
}

// Err* are used for checking error type with `errors.Is`
var ErrTethysErrorConfig = fmt.Errorf("TethysErrorConfig")
var ErrTethysErrorTransport = fmt.Errorf("TethysErrorTransport")
var ErrTethysErrorTls = fmt.Errorf("TethysErrorTls")
var ErrTethysErrorAuth = fmt.Errorf("TethysErrorAuth")
var ErrTethysErrorTimeout = fmt.Errorf("TethysErrorTimeout")
var ErrTethysErrorDialect = fmt.Errorf("TethysErrorDialect")
var ErrTethysErrorIntegrity = fmt.Errorf("TethysErrorIntegrity")
var ErrTethysErrorServer = fmt.Errorf("TethysErrorServer")
var ErrTethysErrorPoolClosed = fmt.Errorf("TethysErrorPoolClosed")
var ErrTethysErrorRuntime = fmt.Errorf("TethysErrorRuntime")

// Variant structs
type TethysErrorConfig struct {
	Message string
}

func NewTethysErrorConfig(
	message string,
) *TethysError {
	return &TethysError{err: &TethysErrorConfig{
		Message: message}}
}

func (e TethysErrorConfig) destroy() {
	FfiDestroyerString{}.Destroy(e.Message)
}

func (err TethysErrorConfig) Error() string {
	return fmt.Sprint("Config",
		": ",

		"Message=",
		err.Message,
	)
}

func (self TethysErrorConfig) Is(target error) bool {
	return target == ErrTethysErrorConfig
}

type TethysErrorTransport struct {
	Message string
}

func NewTethysErrorTransport(
	message string,
) *TethysError {
	return &TethysError{err: &TethysErrorTransport{
		Message: message}}
}

func (e TethysErrorTransport) destroy() {
	FfiDestroyerString{}.Destroy(e.Message)
}

func (err TethysErrorTransport) Error() string {
	return fmt.Sprint("Transport",
		": ",

		"Message=",
		err.Message,
	)
}

func (self TethysErrorTransport) Is(target error) bool {
	return target == ErrTethysErrorTransport
}

type TethysErrorTls struct {
	Message string
}

func NewTethysErrorTls(
	message string,
) *TethysError {
	return &TethysError{err: &TethysErrorTls{
		Message: message}}
}

func (e TethysErrorTls) destroy() {
	FfiDestroyerString{}.Destroy(e.Message)
}

func (err TethysErrorTls) Error() string {
	return fmt.Sprint("Tls",
		": ",

		"Message=",
		err.Message,
	)
}

func (self TethysErrorTls) Is(target error) bool {
	return target == ErrTethysErrorTls
}

type TethysErrorAuth struct {
	Message string
}

func NewTethysErrorAuth(
	message string,
) *TethysError {
	return &TethysError{err: &TethysErrorAuth{
		Message: message}}
}

func (e TethysErrorAuth) destroy() {
	FfiDestroyerString{}.Destroy(e.Message)
}

func (err TethysErrorAuth) Error() string {
	return fmt.Sprint("Auth",
		": ",

		"Message=",
		err.Message,
	)
}

func (self TethysErrorAuth) Is(target error) bool {
	return target == ErrTethysErrorAuth
}

type TethysErrorTimeout struct {
	Operation string
	TimeoutMs uint64
	Message   string
}

func NewTethysErrorTimeout(
	operation string,
	timeoutMs uint64,
	message string,
) *TethysError {
	return &TethysError{err: &TethysErrorTimeout{
		Operation: operation,
		TimeoutMs: timeoutMs,
		Message:   message}}
}

func (e TethysErrorTimeout) destroy() {
	FfiDestroyerString{}.Destroy(e.Operation)
	FfiDestroyerUint64{}.Destroy(e.TimeoutMs)
	FfiDestroyerString{}.Destroy(e.Message)
}

func (err TethysErrorTimeout) Error() string {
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

func (self TethysErrorTimeout) Is(target error) bool {
	return target == ErrTethysErrorTimeout
}

type TethysErrorDialect struct {
	Code         string
	Message      string
	Location     *TethysErrorLocation
	ExpectedType *string
	ReceivedType *string
	StepIndex    *uint32
	Hint         *string
}

func NewTethysErrorDialect(
	code string,
	message string,
	location *TethysErrorLocation,
	expectedType *string,
	receivedType *string,
	stepIndex *uint32,
	hint *string,
) *TethysError {
	return &TethysError{err: &TethysErrorDialect{
		Code:         code,
		Message:      message,
		Location:     location,
		ExpectedType: expectedType,
		ReceivedType: receivedType,
		StepIndex:    stepIndex,
		Hint:         hint}}
}

func (e TethysErrorDialect) destroy() {
	FfiDestroyerString{}.Destroy(e.Code)
	FfiDestroyerString{}.Destroy(e.Message)
	FfiDestroyerOptionalTethysErrorLocation{}.Destroy(e.Location)
	FfiDestroyerOptionalString{}.Destroy(e.ExpectedType)
	FfiDestroyerOptionalString{}.Destroy(e.ReceivedType)
	FfiDestroyerOptionalUint32{}.Destroy(e.StepIndex)
	FfiDestroyerOptionalString{}.Destroy(e.Hint)
}

func (err TethysErrorDialect) Error() string {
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

func (self TethysErrorDialect) Is(target error) bool {
	return target == ErrTethysErrorDialect
}

type TethysErrorIntegrity struct {
	Message string
}

func NewTethysErrorIntegrity(
	message string,
) *TethysError {
	return &TethysError{err: &TethysErrorIntegrity{
		Message: message}}
}

func (e TethysErrorIntegrity) destroy() {
	FfiDestroyerString{}.Destroy(e.Message)
}

func (err TethysErrorIntegrity) Error() string {
	return fmt.Sprint("Integrity",
		": ",

		"Message=",
		err.Message,
	)
}

func (self TethysErrorIntegrity) Is(target error) bool {
	return target == ErrTethysErrorIntegrity
}

type TethysErrorServer struct {
	Code      string
	Message   string
	StepIndex *uint32
	Hint      *string
}

func NewTethysErrorServer(
	code string,
	message string,
	stepIndex *uint32,
	hint *string,
) *TethysError {
	return &TethysError{err: &TethysErrorServer{
		Code:      code,
		Message:   message,
		StepIndex: stepIndex,
		Hint:      hint}}
}

func (e TethysErrorServer) destroy() {
	FfiDestroyerString{}.Destroy(e.Code)
	FfiDestroyerString{}.Destroy(e.Message)
	FfiDestroyerOptionalUint32{}.Destroy(e.StepIndex)
	FfiDestroyerOptionalString{}.Destroy(e.Hint)
}

func (err TethysErrorServer) Error() string {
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

func (self TethysErrorServer) Is(target error) bool {
	return target == ErrTethysErrorServer
}

type TethysErrorPoolClosed struct {
}

func NewTethysErrorPoolClosed() *TethysError {
	return &TethysError{err: &TethysErrorPoolClosed{}}
}

func (e TethysErrorPoolClosed) destroy() {
}

func (err TethysErrorPoolClosed) Error() string {
	return fmt.Sprint("PoolClosed")
}

func (self TethysErrorPoolClosed) Is(target error) bool {
	return target == ErrTethysErrorPoolClosed
}

type TethysErrorRuntime struct {
	Message string
}

func NewTethysErrorRuntime(
	message string,
) *TethysError {
	return &TethysError{err: &TethysErrorRuntime{
		Message: message}}
}

func (e TethysErrorRuntime) destroy() {
	FfiDestroyerString{}.Destroy(e.Message)
}

func (err TethysErrorRuntime) Error() string {
	return fmt.Sprint("Runtime",
		": ",

		"Message=",
		err.Message,
	)
}

func (self TethysErrorRuntime) Is(target error) bool {
	return target == ErrTethysErrorRuntime
}

type FfiConverterTethysError struct{}

var FfiConverterTethysErrorINSTANCE = FfiConverterTethysError{}

func (c FfiConverterTethysError) Lift(eb RustBufferI) *TethysError {
	return LiftFromRustBuffer[*TethysError](c, eb)
}

func (c FfiConverterTethysError) Lower(value *TethysError) C.RustBuffer {
	return LowerIntoRustBuffer[*TethysError](c, value)
}

func (c FfiConverterTethysError) LowerExternal(value *TethysError) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[*TethysError](c, value))
}

func (c FfiConverterTethysError) Read(reader io.Reader) *TethysError {
	errorID := readUint32(reader)

	switch errorID {
	case 1:
		return &TethysError{&TethysErrorConfig{
			Message: FfiConverterStringINSTANCE.Read(reader),
		}}
	case 2:
		return &TethysError{&TethysErrorTransport{
			Message: FfiConverterStringINSTANCE.Read(reader),
		}}
	case 3:
		return &TethysError{&TethysErrorTls{
			Message: FfiConverterStringINSTANCE.Read(reader),
		}}
	case 4:
		return &TethysError{&TethysErrorAuth{
			Message: FfiConverterStringINSTANCE.Read(reader),
		}}
	case 5:
		return &TethysError{&TethysErrorTimeout{
			Operation: FfiConverterStringINSTANCE.Read(reader),
			TimeoutMs: FfiConverterUint64INSTANCE.Read(reader),
			Message:   FfiConverterStringINSTANCE.Read(reader),
		}}
	case 6:
		return &TethysError{&TethysErrorDialect{
			Code:         FfiConverterStringINSTANCE.Read(reader),
			Message:      FfiConverterStringINSTANCE.Read(reader),
			Location:     FfiConverterOptionalTethysErrorLocationINSTANCE.Read(reader),
			ExpectedType: FfiConverterOptionalStringINSTANCE.Read(reader),
			ReceivedType: FfiConverterOptionalStringINSTANCE.Read(reader),
			StepIndex:    FfiConverterOptionalUint32INSTANCE.Read(reader),
			Hint:         FfiConverterOptionalStringINSTANCE.Read(reader),
		}}
	case 7:
		return &TethysError{&TethysErrorIntegrity{
			Message: FfiConverterStringINSTANCE.Read(reader),
		}}
	case 8:
		return &TethysError{&TethysErrorServer{
			Code:      FfiConverterStringINSTANCE.Read(reader),
			Message:   FfiConverterStringINSTANCE.Read(reader),
			StepIndex: FfiConverterOptionalUint32INSTANCE.Read(reader),
			Hint:      FfiConverterOptionalStringINSTANCE.Read(reader),
		}}
	case 9:
		return &TethysError{&TethysErrorPoolClosed{}}
	case 10:
		return &TethysError{&TethysErrorRuntime{
			Message: FfiConverterStringINSTANCE.Read(reader),
		}}
	default:
		panic(fmt.Sprintf("Unknown error code %d in FfiConverterTethysError.Read()", errorID))
	}
}

func (c FfiConverterTethysError) Write(writer io.Writer, value *TethysError) {
	switch variantValue := value.err.(type) {
	case *TethysErrorConfig:
		writeInt32(writer, 1)
		FfiConverterStringINSTANCE.Write(writer, variantValue.Message)
	case *TethysErrorTransport:
		writeInt32(writer, 2)
		FfiConverterStringINSTANCE.Write(writer, variantValue.Message)
	case *TethysErrorTls:
		writeInt32(writer, 3)
		FfiConverterStringINSTANCE.Write(writer, variantValue.Message)
	case *TethysErrorAuth:
		writeInt32(writer, 4)
		FfiConverterStringINSTANCE.Write(writer, variantValue.Message)
	case *TethysErrorTimeout:
		writeInt32(writer, 5)
		FfiConverterStringINSTANCE.Write(writer, variantValue.Operation)
		FfiConverterUint64INSTANCE.Write(writer, variantValue.TimeoutMs)
		FfiConverterStringINSTANCE.Write(writer, variantValue.Message)
	case *TethysErrorDialect:
		writeInt32(writer, 6)
		FfiConverterStringINSTANCE.Write(writer, variantValue.Code)
		FfiConverterStringINSTANCE.Write(writer, variantValue.Message)
		FfiConverterOptionalTethysErrorLocationINSTANCE.Write(writer, variantValue.Location)
		FfiConverterOptionalStringINSTANCE.Write(writer, variantValue.ExpectedType)
		FfiConverterOptionalStringINSTANCE.Write(writer, variantValue.ReceivedType)
		FfiConverterOptionalUint32INSTANCE.Write(writer, variantValue.StepIndex)
		FfiConverterOptionalStringINSTANCE.Write(writer, variantValue.Hint)
	case *TethysErrorIntegrity:
		writeInt32(writer, 7)
		FfiConverterStringINSTANCE.Write(writer, variantValue.Message)
	case *TethysErrorServer:
		writeInt32(writer, 8)
		FfiConverterStringINSTANCE.Write(writer, variantValue.Code)
		FfiConverterStringINSTANCE.Write(writer, variantValue.Message)
		FfiConverterOptionalUint32INSTANCE.Write(writer, variantValue.StepIndex)
		FfiConverterOptionalStringINSTANCE.Write(writer, variantValue.Hint)
	case *TethysErrorPoolClosed:
		writeInt32(writer, 9)
	case *TethysErrorRuntime:
		writeInt32(writer, 10)
		FfiConverterStringINSTANCE.Write(writer, variantValue.Message)
	default:
		_ = variantValue
		panic(fmt.Sprintf("invalid error value `%v` in FfiConverterTethysError.Write", value))
	}
}

type FfiDestroyerTethysError struct{}

func (_ FfiDestroyerTethysError) Destroy(value *TethysError) {
	switch variantValue := value.err.(type) {
	case TethysErrorConfig:
		variantValue.destroy()
	case TethysErrorTransport:
		variantValue.destroy()
	case TethysErrorTls:
		variantValue.destroy()
	case TethysErrorAuth:
		variantValue.destroy()
	case TethysErrorTimeout:
		variantValue.destroy()
	case TethysErrorDialect:
		variantValue.destroy()
	case TethysErrorIntegrity:
		variantValue.destroy()
	case TethysErrorServer:
		variantValue.destroy()
	case TethysErrorPoolClosed:
		variantValue.destroy()
	case TethysErrorRuntime:
		variantValue.destroy()
	default:
		_ = variantValue
		panic(fmt.Sprintf("invalid error value `%v` in FfiDestroyerTethysError.Destroy", value))
	}
}

type TethysStepOutput interface {
	Destroy()
}
type TethysStepOutputNamespaceCreated struct {
	Namespace string
}

func (e TethysStepOutputNamespaceCreated) Destroy() {
	FfiDestroyerString{}.Destroy(e.Namespace)
}

type TethysStepOutputNamespaceSelected struct {
	ActiveNamespace string
}

func (e TethysStepOutputNamespaceSelected) Destroy() {
	FfiDestroyerString{}.Destroy(e.ActiveNamespace)
}

type TethysStepOutputTableDefined struct {
	Table string
}

func (e TethysStepOutputTableDefined) Destroy() {
	FfiDestroyerString{}.Destroy(e.Table)
}

type TethysStepOutputInserted struct {
	Table      string
	PrimaryKey string
}

func (e TethysStepOutputInserted) Destroy() {
	FfiDestroyerString{}.Destroy(e.Table)
	FfiDestroyerString{}.Destroy(e.PrimaryKey)
}

type TethysStepOutputMutated struct {
	Table   string
	Updated uint64
}

func (e TethysStepOutputMutated) Destroy() {
	FfiDestroyerString{}.Destroy(e.Table)
	FfiDestroyerUint64{}.Destroy(e.Updated)
}

type TethysStepOutputRemoved struct {
	Table   string
	Removed uint64
}

func (e TethysStepOutputRemoved) Destroy() {
	FfiDestroyerString{}.Destroy(e.Table)
	FfiDestroyerUint64{}.Destroy(e.Removed)
}

type TethysStepOutputAsserted struct {
	Table string
	Count uint64
}

func (e TethysStepOutputAsserted) Destroy() {
	FfiDestroyerString{}.Destroy(e.Table)
	FfiDestroyerUint64{}.Destroy(e.Count)
}

type TethysStepOutputProjected struct {
	Page TethysQueryPage
}

func (e TethysStepOutputProjected) Destroy() {
	FfiDestroyerTethysQueryPage{}.Destroy(e.Page)
}

type FfiConverterTethysStepOutput struct{}

var FfiConverterTethysStepOutputINSTANCE = FfiConverterTethysStepOutput{}

func (c FfiConverterTethysStepOutput) Lift(rb RustBufferI) TethysStepOutput {
	return LiftFromRustBuffer[TethysStepOutput](c, rb)
}

func (c FfiConverterTethysStepOutput) Lower(value TethysStepOutput) C.RustBuffer {
	return LowerIntoRustBuffer[TethysStepOutput](c, value)
}

func (c FfiConverterTethysStepOutput) LowerExternal(value TethysStepOutput) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[TethysStepOutput](c, value))
}
func (FfiConverterTethysStepOutput) Read(reader io.Reader) TethysStepOutput {
	id := readInt32(reader)
	switch id {
	case 1:
		return TethysStepOutputNamespaceCreated{
			FfiConverterStringINSTANCE.Read(reader),
		}
	case 2:
		return TethysStepOutputNamespaceSelected{
			FfiConverterStringINSTANCE.Read(reader),
		}
	case 3:
		return TethysStepOutputTableDefined{
			FfiConverterStringINSTANCE.Read(reader),
		}
	case 4:
		return TethysStepOutputInserted{
			FfiConverterStringINSTANCE.Read(reader),
			FfiConverterStringINSTANCE.Read(reader),
		}
	case 5:
		return TethysStepOutputMutated{
			FfiConverterStringINSTANCE.Read(reader),
			FfiConverterUint64INSTANCE.Read(reader),
		}
	case 6:
		return TethysStepOutputRemoved{
			FfiConverterStringINSTANCE.Read(reader),
			FfiConverterUint64INSTANCE.Read(reader),
		}
	case 7:
		return TethysStepOutputAsserted{
			FfiConverterStringINSTANCE.Read(reader),
			FfiConverterUint64INSTANCE.Read(reader),
		}
	case 8:
		return TethysStepOutputProjected{
			FfiConverterTethysQueryPageINSTANCE.Read(reader),
		}
	default:
		panic(fmt.Sprintf("invalid enum value %v in FfiConverterTethysStepOutput.Read()", id))
	}
}

func (FfiConverterTethysStepOutput) Write(writer io.Writer, value TethysStepOutput) {
	switch variant_value := value.(type) {
	case TethysStepOutputNamespaceCreated:
		writeInt32(writer, 1)
		FfiConverterStringINSTANCE.Write(writer, variant_value.Namespace)
	case TethysStepOutputNamespaceSelected:
		writeInt32(writer, 2)
		FfiConverterStringINSTANCE.Write(writer, variant_value.ActiveNamespace)
	case TethysStepOutputTableDefined:
		writeInt32(writer, 3)
		FfiConverterStringINSTANCE.Write(writer, variant_value.Table)
	case TethysStepOutputInserted:
		writeInt32(writer, 4)
		FfiConverterStringINSTANCE.Write(writer, variant_value.Table)
		FfiConverterStringINSTANCE.Write(writer, variant_value.PrimaryKey)
	case TethysStepOutputMutated:
		writeInt32(writer, 5)
		FfiConverterStringINSTANCE.Write(writer, variant_value.Table)
		FfiConverterUint64INSTANCE.Write(writer, variant_value.Updated)
	case TethysStepOutputRemoved:
		writeInt32(writer, 6)
		FfiConverterStringINSTANCE.Write(writer, variant_value.Table)
		FfiConverterUint64INSTANCE.Write(writer, variant_value.Removed)
	case TethysStepOutputAsserted:
		writeInt32(writer, 7)
		FfiConverterStringINSTANCE.Write(writer, variant_value.Table)
		FfiConverterUint64INSTANCE.Write(writer, variant_value.Count)
	case TethysStepOutputProjected:
		writeInt32(writer, 8)
		FfiConverterTethysQueryPageINSTANCE.Write(writer, variant_value.Page)
	default:
		_ = variant_value
		panic(fmt.Sprintf("invalid enum value `%v` in FfiConverterTethysStepOutput.Write", value))
	}
}

type FfiDestroyerTethysStepOutput struct{}

func (_ FfiDestroyerTethysStepOutput) Destroy(value TethysStepOutput) {
	value.Destroy()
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

type FfiConverterOptionalTethysErrorLocation struct{}

var FfiConverterOptionalTethysErrorLocationINSTANCE = FfiConverterOptionalTethysErrorLocation{}

func (c FfiConverterOptionalTethysErrorLocation) Lift(rb RustBufferI) *TethysErrorLocation {
	return LiftFromRustBuffer[*TethysErrorLocation](c, rb)
}

func (_ FfiConverterOptionalTethysErrorLocation) Read(reader io.Reader) *TethysErrorLocation {
	if readInt8(reader) == 0 {
		return nil
	}
	temp := FfiConverterTethysErrorLocationINSTANCE.Read(reader)
	return &temp
}

func (c FfiConverterOptionalTethysErrorLocation) Lower(value *TethysErrorLocation) C.RustBuffer {
	return LowerIntoRustBuffer[*TethysErrorLocation](c, value)
}

func (c FfiConverterOptionalTethysErrorLocation) LowerExternal(value *TethysErrorLocation) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[*TethysErrorLocation](c, value))
}

func (_ FfiConverterOptionalTethysErrorLocation) Write(writer io.Writer, value *TethysErrorLocation) {
	if value == nil {
		writeInt8(writer, 0)
	} else {
		writeInt8(writer, 1)
		FfiConverterTethysErrorLocationINSTANCE.Write(writer, *value)
	}
}

type FfiDestroyerOptionalTethysErrorLocation struct{}

func (_ FfiDestroyerOptionalTethysErrorLocation) Destroy(value *TethysErrorLocation) {
	if value != nil {
		FfiDestroyerTethysErrorLocation{}.Destroy(*value)
	}
}

type FfiConverterOptionalTethysReplicationHealth struct{}

var FfiConverterOptionalTethysReplicationHealthINSTANCE = FfiConverterOptionalTethysReplicationHealth{}

func (c FfiConverterOptionalTethysReplicationHealth) Lift(rb RustBufferI) *TethysReplicationHealth {
	return LiftFromRustBuffer[*TethysReplicationHealth](c, rb)
}

func (_ FfiConverterOptionalTethysReplicationHealth) Read(reader io.Reader) *TethysReplicationHealth {
	if readInt8(reader) == 0 {
		return nil
	}
	temp := FfiConverterTethysReplicationHealthINSTANCE.Read(reader)
	return &temp
}

func (c FfiConverterOptionalTethysReplicationHealth) Lower(value *TethysReplicationHealth) C.RustBuffer {
	return LowerIntoRustBuffer[*TethysReplicationHealth](c, value)
}

func (c FfiConverterOptionalTethysReplicationHealth) LowerExternal(value *TethysReplicationHealth) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[*TethysReplicationHealth](c, value))
}

func (_ FfiConverterOptionalTethysReplicationHealth) Write(writer io.Writer, value *TethysReplicationHealth) {
	if value == nil {
		writeInt8(writer, 0)
	} else {
		writeInt8(writer, 1)
		FfiConverterTethysReplicationHealthINSTANCE.Write(writer, *value)
	}
}

type FfiDestroyerOptionalTethysReplicationHealth struct{}

func (_ FfiDestroyerOptionalTethysReplicationHealth) Destroy(value *TethysReplicationHealth) {
	if value != nil {
		FfiDestroyerTethysReplicationHealth{}.Destroy(*value)
	}
}

type FfiConverterOptionalTethysStoreHealth struct{}

var FfiConverterOptionalTethysStoreHealthINSTANCE = FfiConverterOptionalTethysStoreHealth{}

func (c FfiConverterOptionalTethysStoreHealth) Lift(rb RustBufferI) *TethysStoreHealth {
	return LiftFromRustBuffer[*TethysStoreHealth](c, rb)
}

func (_ FfiConverterOptionalTethysStoreHealth) Read(reader io.Reader) *TethysStoreHealth {
	if readInt8(reader) == 0 {
		return nil
	}
	temp := FfiConverterTethysStoreHealthINSTANCE.Read(reader)
	return &temp
}

func (c FfiConverterOptionalTethysStoreHealth) Lower(value *TethysStoreHealth) C.RustBuffer {
	return LowerIntoRustBuffer[*TethysStoreHealth](c, value)
}

func (c FfiConverterOptionalTethysStoreHealth) LowerExternal(value *TethysStoreHealth) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[*TethysStoreHealth](c, value))
}

func (_ FfiConverterOptionalTethysStoreHealth) Write(writer io.Writer, value *TethysStoreHealth) {
	if value == nil {
		writeInt8(writer, 0)
	} else {
		writeInt8(writer, 1)
		FfiConverterTethysStoreHealthINSTANCE.Write(writer, *value)
	}
}

type FfiDestroyerOptionalTethysStoreHealth struct{}

func (_ FfiDestroyerOptionalTethysStoreHealth) Destroy(value *TethysStoreHealth) {
	if value != nil {
		FfiDestroyerTethysStoreHealth{}.Destroy(*value)
	}
}

type FfiConverterSequenceUint64 struct{}

var FfiConverterSequenceUint64INSTANCE = FfiConverterSequenceUint64{}

func (c FfiConverterSequenceUint64) Lift(rb RustBufferI) []uint64 {
	return LiftFromRustBuffer[[]uint64](c, rb)
}

func (c FfiConverterSequenceUint64) Read(reader io.Reader) []uint64 {
	length := readInt32(reader)
	if length == 0 {
		return nil
	}
	result := make([]uint64, 0, length)
	for i := int32(0); i < length; i++ {
		result = append(result, FfiConverterUint64INSTANCE.Read(reader))
	}
	return result
}

func (c FfiConverterSequenceUint64) Lower(value []uint64) C.RustBuffer {
	return LowerIntoRustBuffer[[]uint64](c, value)
}

func (c FfiConverterSequenceUint64) LowerExternal(value []uint64) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[[]uint64](c, value))
}

func (c FfiConverterSequenceUint64) Write(writer io.Writer, value []uint64) {
	if len(value) > math.MaxInt32 {
		panic("[]uint64 is too large to fit into Int32")
	}

	writeInt32(writer, int32(len(value)))
	for _, item := range value {
		FfiConverterUint64INSTANCE.Write(writer, item)
	}
}

type FfiDestroyerSequenceUint64 struct{}

func (FfiDestroyerSequenceUint64) Destroy(sequence []uint64) {
	for _, value := range sequence {
		FfiDestroyerUint64{}.Destroy(value)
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

type FfiConverterSequenceTethysEndpoint struct{}

var FfiConverterSequenceTethysEndpointINSTANCE = FfiConverterSequenceTethysEndpoint{}

func (c FfiConverterSequenceTethysEndpoint) Lift(rb RustBufferI) []TethysEndpoint {
	return LiftFromRustBuffer[[]TethysEndpoint](c, rb)
}

func (c FfiConverterSequenceTethysEndpoint) Read(reader io.Reader) []TethysEndpoint {
	length := readInt32(reader)
	if length == 0 {
		return nil
	}
	result := make([]TethysEndpoint, 0, length)
	for i := int32(0); i < length; i++ {
		result = append(result, FfiConverterTethysEndpointINSTANCE.Read(reader))
	}
	return result
}

func (c FfiConverterSequenceTethysEndpoint) Lower(value []TethysEndpoint) C.RustBuffer {
	return LowerIntoRustBuffer[[]TethysEndpoint](c, value)
}

func (c FfiConverterSequenceTethysEndpoint) LowerExternal(value []TethysEndpoint) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[[]TethysEndpoint](c, value))
}

func (c FfiConverterSequenceTethysEndpoint) Write(writer io.Writer, value []TethysEndpoint) {
	if len(value) > math.MaxInt32 {
		panic("[]TethysEndpoint is too large to fit into Int32")
	}

	writeInt32(writer, int32(len(value)))
	for _, item := range value {
		FfiConverterTethysEndpointINSTANCE.Write(writer, item)
	}
}

type FfiDestroyerSequenceTethysEndpoint struct{}

func (FfiDestroyerSequenceTethysEndpoint) Destroy(sequence []TethysEndpoint) {
	for _, value := range sequence {
		FfiDestroyerTethysEndpoint{}.Destroy(value)
	}
}

type FfiConverterSequenceTethysPoolHealth struct{}

var FfiConverterSequenceTethysPoolHealthINSTANCE = FfiConverterSequenceTethysPoolHealth{}

func (c FfiConverterSequenceTethysPoolHealth) Lift(rb RustBufferI) []TethysPoolHealth {
	return LiftFromRustBuffer[[]TethysPoolHealth](c, rb)
}

func (c FfiConverterSequenceTethysPoolHealth) Read(reader io.Reader) []TethysPoolHealth {
	length := readInt32(reader)
	if length == 0 {
		return nil
	}
	result := make([]TethysPoolHealth, 0, length)
	for i := int32(0); i < length; i++ {
		result = append(result, FfiConverterTethysPoolHealthINSTANCE.Read(reader))
	}
	return result
}

func (c FfiConverterSequenceTethysPoolHealth) Lower(value []TethysPoolHealth) C.RustBuffer {
	return LowerIntoRustBuffer[[]TethysPoolHealth](c, value)
}

func (c FfiConverterSequenceTethysPoolHealth) LowerExternal(value []TethysPoolHealth) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[[]TethysPoolHealth](c, value))
}

func (c FfiConverterSequenceTethysPoolHealth) Write(writer io.Writer, value []TethysPoolHealth) {
	if len(value) > math.MaxInt32 {
		panic("[]TethysPoolHealth is too large to fit into Int32")
	}

	writeInt32(writer, int32(len(value)))
	for _, item := range value {
		FfiConverterTethysPoolHealthINSTANCE.Write(writer, item)
	}
}

type FfiDestroyerSequenceTethysPoolHealth struct{}

func (FfiDestroyerSequenceTethysPoolHealth) Destroy(sequence []TethysPoolHealth) {
	for _, value := range sequence {
		FfiDestroyerTethysPoolHealth{}.Destroy(value)
	}
}

type FfiConverterSequenceTethysQuarantinedInfo struct{}

var FfiConverterSequenceTethysQuarantinedInfoINSTANCE = FfiConverterSequenceTethysQuarantinedInfo{}

func (c FfiConverterSequenceTethysQuarantinedInfo) Lift(rb RustBufferI) []TethysQuarantinedInfo {
	return LiftFromRustBuffer[[]TethysQuarantinedInfo](c, rb)
}

func (c FfiConverterSequenceTethysQuarantinedInfo) Read(reader io.Reader) []TethysQuarantinedInfo {
	length := readInt32(reader)
	if length == 0 {
		return nil
	}
	result := make([]TethysQuarantinedInfo, 0, length)
	for i := int32(0); i < length; i++ {
		result = append(result, FfiConverterTethysQuarantinedInfoINSTANCE.Read(reader))
	}
	return result
}

func (c FfiConverterSequenceTethysQuarantinedInfo) Lower(value []TethysQuarantinedInfo) C.RustBuffer {
	return LowerIntoRustBuffer[[]TethysQuarantinedInfo](c, value)
}

func (c FfiConverterSequenceTethysQuarantinedInfo) LowerExternal(value []TethysQuarantinedInfo) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[[]TethysQuarantinedInfo](c, value))
}

func (c FfiConverterSequenceTethysQuarantinedInfo) Write(writer io.Writer, value []TethysQuarantinedInfo) {
	if len(value) > math.MaxInt32 {
		panic("[]TethysQuarantinedInfo is too large to fit into Int32")
	}

	writeInt32(writer, int32(len(value)))
	for _, item := range value {
		FfiConverterTethysQuarantinedInfoINSTANCE.Write(writer, item)
	}
}

type FfiDestroyerSequenceTethysQuarantinedInfo struct{}

func (FfiDestroyerSequenceTethysQuarantinedInfo) Destroy(sequence []TethysQuarantinedInfo) {
	for _, value := range sequence {
		FfiDestroyerTethysQuarantinedInfo{}.Destroy(value)
	}
}

type FfiConverterSequenceTethysReplicaHealth struct{}

var FfiConverterSequenceTethysReplicaHealthINSTANCE = FfiConverterSequenceTethysReplicaHealth{}

func (c FfiConverterSequenceTethysReplicaHealth) Lift(rb RustBufferI) []TethysReplicaHealth {
	return LiftFromRustBuffer[[]TethysReplicaHealth](c, rb)
}

func (c FfiConverterSequenceTethysReplicaHealth) Read(reader io.Reader) []TethysReplicaHealth {
	length := readInt32(reader)
	if length == 0 {
		return nil
	}
	result := make([]TethysReplicaHealth, 0, length)
	for i := int32(0); i < length; i++ {
		result = append(result, FfiConverterTethysReplicaHealthINSTANCE.Read(reader))
	}
	return result
}

func (c FfiConverterSequenceTethysReplicaHealth) Lower(value []TethysReplicaHealth) C.RustBuffer {
	return LowerIntoRustBuffer[[]TethysReplicaHealth](c, value)
}

func (c FfiConverterSequenceTethysReplicaHealth) LowerExternal(value []TethysReplicaHealth) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[[]TethysReplicaHealth](c, value))
}

func (c FfiConverterSequenceTethysReplicaHealth) Write(writer io.Writer, value []TethysReplicaHealth) {
	if len(value) > math.MaxInt32 {
		panic("[]TethysReplicaHealth is too large to fit into Int32")
	}

	writeInt32(writer, int32(len(value)))
	for _, item := range value {
		FfiConverterTethysReplicaHealthINSTANCE.Write(writer, item)
	}
}

type FfiDestroyerSequenceTethysReplicaHealth struct{}

func (FfiDestroyerSequenceTethysReplicaHealth) Destroy(sequence []TethysReplicaHealth) {
	for _, value := range sequence {
		FfiDestroyerTethysReplicaHealth{}.Destroy(value)
	}
}

type FfiConverterSequenceTethysStepResult struct{}

var FfiConverterSequenceTethysStepResultINSTANCE = FfiConverterSequenceTethysStepResult{}

func (c FfiConverterSequenceTethysStepResult) Lift(rb RustBufferI) []TethysStepResult {
	return LiftFromRustBuffer[[]TethysStepResult](c, rb)
}

func (c FfiConverterSequenceTethysStepResult) Read(reader io.Reader) []TethysStepResult {
	length := readInt32(reader)
	if length == 0 {
		return nil
	}
	result := make([]TethysStepResult, 0, length)
	for i := int32(0); i < length; i++ {
		result = append(result, FfiConverterTethysStepResultINSTANCE.Read(reader))
	}
	return result
}

func (c FfiConverterSequenceTethysStepResult) Lower(value []TethysStepResult) C.RustBuffer {
	return LowerIntoRustBuffer[[]TethysStepResult](c, value)
}

func (c FfiConverterSequenceTethysStepResult) LowerExternal(value []TethysStepResult) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[[]TethysStepResult](c, value))
}

func (c FfiConverterSequenceTethysStepResult) Write(writer io.Writer, value []TethysStepResult) {
	if len(value) > math.MaxInt32 {
		panic("[]TethysStepResult is too large to fit into Int32")
	}

	writeInt32(writer, int32(len(value)))
	for _, item := range value {
		FfiConverterTethysStepResultINSTANCE.Write(writer, item)
	}
}

type FfiDestroyerSequenceTethysStepResult struct{}

func (FfiDestroyerSequenceTethysStepResult) Destroy(sequence []TethysStepResult) {
	for _, value := range sequence {
		FfiDestroyerTethysStepResult{}.Destroy(value)
	}
}

type FfiConverterSequenceTethysTroubleInfo struct{}

var FfiConverterSequenceTethysTroubleInfoINSTANCE = FfiConverterSequenceTethysTroubleInfo{}

func (c FfiConverterSequenceTethysTroubleInfo) Lift(rb RustBufferI) []TethysTroubleInfo {
	return LiftFromRustBuffer[[]TethysTroubleInfo](c, rb)
}

func (c FfiConverterSequenceTethysTroubleInfo) Read(reader io.Reader) []TethysTroubleInfo {
	length := readInt32(reader)
	if length == 0 {
		return nil
	}
	result := make([]TethysTroubleInfo, 0, length)
	for i := int32(0); i < length; i++ {
		result = append(result, FfiConverterTethysTroubleInfoINSTANCE.Read(reader))
	}
	return result
}

func (c FfiConverterSequenceTethysTroubleInfo) Lower(value []TethysTroubleInfo) C.RustBuffer {
	return LowerIntoRustBuffer[[]TethysTroubleInfo](c, value)
}

func (c FfiConverterSequenceTethysTroubleInfo) LowerExternal(value []TethysTroubleInfo) ExternalCRustBuffer {
	return RustBufferFromC(LowerIntoRustBuffer[[]TethysTroubleInfo](c, value))
}

func (c FfiConverterSequenceTethysTroubleInfo) Write(writer io.Writer, value []TethysTroubleInfo) {
	if len(value) > math.MaxInt32 {
		panic("[]TethysTroubleInfo is too large to fit into Int32")
	}

	writeInt32(writer, int32(len(value)))
	for _, item := range value {
		FfiConverterTethysTroubleInfoINSTANCE.Write(writer, item)
	}
}

type FfiDestroyerSequenceTethysTroubleInfo struct{}

func (FfiDestroyerSequenceTethysTroubleInfo) Destroy(sequence []TethysTroubleInfo) {
	for _, value := range sequence {
		FfiDestroyerTethysTroubleInfo{}.Destroy(value)
	}
}
