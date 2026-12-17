package permissions

import "github.com/johnsiilver/cow"

var (
	sr cow.ReadOnlySlice[int]
	sv cow.SliceRead[int]
	mr cow.ReadOnlyMap[int, int]
	mv cow.MapRead[int, int]
	_                 = cow.SliceEditor[int](sr)      // ERROR cannot convert
	_                 = cow.Slice[int](sv)            // ERROR cannot convert
	_                 = cow.ReadOnlySlice[int](sv)    // ERROR cannot convert
	_                 = cow.SliceEditor[int](sv)      // ERROR cannot convert
	_                 = cow.MapEditor[int, int](mr)   // ERROR cannot convert
	_                 = cow.Map[int, int](mv)         // ERROR cannot convert
	_                 = cow.ReadOnlyMap[int, int](mv) // ERROR cannot convert
	_                 = cow.MapEditor[int, int](mv)   // ERROR cannot convert
	_                 = sr.Share().Set                // ERROR undefined
	_                 = mr.Share().Set                // ERROR undefined
	_  cow.ByteSource = cow.Slice[int]{}              // ERROR does not implement
)
