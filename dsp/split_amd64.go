package dsp

import (
	"simd/archsimd"
	"unsafe"
)

// split converts interleaved int16 pairs to two float arrays.
func split(x []int16, re, im []float32) {
	n := len(x) / 2
	re, im = re[:n], im[:n]
	i := 0
	for ; i+4 <= n; i += 4 {
		v := archsimd.LoadInt32x4Array((*[4]int32)(unsafe.Pointer(&x[2*i])))
		v.ShiftAllLeft(16).ShiftAllRight(16).ConvertToFloat32().StoreArray((*[4]float32)(unsafe.Pointer(&re[i])))
		v.ShiftAllRight(16).ConvertToFloat32().StoreArray((*[4]float32)(unsafe.Pointer(&im[i])))
	}
	for ; i < n; i++ {
		re[i], im[i] = float32(x[2*i]), float32(x[2*i+1])
	}
}
