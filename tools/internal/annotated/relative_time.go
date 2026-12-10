// Copyright 2023-2026 Buf Technologies, Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package annotated

import (
	"time"

	"google.golang.org/protobuf/reflect/protoreflect"
)

const (
	timestampFullName = "google.protobuf.Timestamp"
	nanosPerSecond    = int64(time.Second)
)

// shiftTimestamps adds now to every set google.protobuf.Timestamp reachable
// from msg, treating each one as an offset from the Unix epoch. It descends
// into singular message fields, list items, and map values.
func shiftTimestamps(msg protoreflect.Message, now time.Time) {
	if msg.Descriptor().FullName() == timestampFullName {
		shiftTimestamp(msg, now)
		return
	}
	msg.Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		switch {
		case field.IsMap():
			if field.MapValue().Message() == nil {
				return true
			}
			value.Map().Range(func(_ protoreflect.MapKey, mapValue protoreflect.Value) bool {
				shiftTimestamps(mapValue.Message(), now)
				return true
			})
		case field.IsList():
			if field.Message() == nil {
				return true
			}
			list := value.List()
			for i := range list.Len() {
				shiftTimestamps(list.Get(i).Message(), now)
			}
		case field.Message() != nil:
			shiftTimestamps(value.Message(), now)
		}
		return true
	})
}

// shiftTimestamp adds now to one google.protobuf.Timestamp, working in
// seconds and nanoseconds so that large offsets can't overflow a
// time.Duration.
func shiftTimestamp(timestamp protoreflect.Message, now time.Time) {
	fields := timestamp.Descriptor().Fields()
	secondsField := fields.ByName("seconds")
	nanosField := fields.ByName("nanos")
	seconds := timestamp.Get(secondsField).Int() + now.Unix()
	nanos := timestamp.Get(nanosField).Int() + int64(now.Nanosecond())
	seconds += nanos / nanosPerSecond
	nanos %= nanosPerSecond
	if nanos < 0 {
		seconds--
		nanos += nanosPerSecond
	}
	timestamp.Set(secondsField, protoreflect.ValueOfInt64(seconds))
	timestamp.Set(nanosField, protoreflect.ValueOfInt32(int32(nanos)))
}
