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

package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"
)

// protoFieldType returns the proto3 field type that holds values of celType,
// or false if no single type does.
func protoFieldType(celType *cel.Type) (string, bool) {
	switch celType.Kind() { //nolint:exhaustive // every other kind is unsupported
	case types.BoolKind:
		return "bool", true
	case types.BytesKind:
		return "bytes", true
	case types.DoubleKind:
		return "double", true
	case types.IntKind:
		return "int64", true
	case types.StringKind:
		return "string", true
	case types.UintKind:
		return "uint64", true
	case types.ListKind:
		itemType := celType.Parameters()[0]
		if itemType.Kind() == types.ListKind {
			return "", false
		}
		itemFieldType, ok := protoFieldType(itemType)
		return "repeated " + itemFieldType, ok
	default:
		return "", false
	}
}

// textValue renders value, which must be of celType, in protobuf text format.
func textValue(value ref.Val, celType *cel.Type) (string, error) {
	if celType.Kind() == types.ListKind {
		items, err := listItems(value)
		if err != nil {
			return "", err
		}
		texts := make([]string, 0, len(items))
		for _, item := range items {
			text, err := textValue(item, celType.Parameters()[0])
			if err != nil {
				return "", err
			}
			texts = append(texts, text)
		}
		return "[" + strings.Join(texts, ", ") + "]", nil
	}
	if value.Type().TypeName() != celType.TypeName() {
		return "", fmt.Errorf("value is a %s, not a %s", value.Type().TypeName(), celType)
	}
	switch native := value.Value().(type) {
	case bool:
		return strconv.FormatBool(native), nil
	case []byte:
		return strconv.Quote(string(native)), nil
	case float64:
		switch {
		case math.IsNaN(native):
			return "nan", nil
		case math.IsInf(native, 1):
			return "inf", nil
		case math.IsInf(native, -1):
			return "-inf", nil
		default:
			return strconv.FormatFloat(native, 'g', -1, 64), nil
		}
	case int64:
		return strconv.FormatInt(native, 10), nil
	case string:
		return strconv.Quote(native), nil
	case uint64:
		return strconv.FormatUint(native, 10), nil
	default:
		return "", fmt.Errorf("unsupported value type %T", native)
	}
}

// wrongValue returns a value of the same type as value that isn't equal to it.
func wrongValue(value ref.Val, celType *cel.Type) (ref.Val, error) {
	if celType.Kind() == types.ListKind {
		items, err := listItems(value)
		if err != nil {
			return nil, err
		}
		extraItem, err := zeroValue(celType.Parameters()[0])
		if err != nil {
			return nil, err
		}
		return types.NewRefValList(types.DefaultTypeAdapter, append(items, extraItem)), nil
	}
	if text, ok := value.(types.String); ok {
		return text + "_wrong", nil
	}
	if zero, err := zeroValue(celType); err != nil || value.Equal(zero) != types.True {
		return zero, err
	}
	switch value.(type) {
	case types.Bool:
		return types.True, nil
	case types.Bytes:
		return types.Bytes("wrong"), nil
	case types.Double:
		return types.Double(1), nil
	case types.Int:
		return types.Int(1), nil
	case types.Uint:
		return types.Uint(1), nil
	default:
		return nil, fmt.Errorf("unsupported type %s", celType)
	}
}

func zeroValue(celType *cel.Type) (ref.Val, error) {
	switch celType.Kind() { //nolint:exhaustive // every other kind is unsupported
	case types.BoolKind:
		return types.False, nil
	case types.BytesKind:
		return types.Bytes{}, nil
	case types.DoubleKind:
		return types.Double(0), nil
	case types.IntKind:
		return types.Int(0), nil
	case types.StringKind:
		return types.String(""), nil
	case types.UintKind:
		return types.Uint(0), nil
	default:
		return nil, fmt.Errorf("unsupported type %s", celType)
	}
}

func listItems(value ref.Val) ([]ref.Val, error) {
	list, ok := value.(traits.Lister)
	if !ok {
		return nil, fmt.Errorf("value is a %s, not a list", value.Type().TypeName())
	}
	var items []ref.Val
	for iterator := list.Iterator(); iterator.HasNext() == types.True; {
		items = append(items, iterator.Next())
	}
	return items, nil
}
