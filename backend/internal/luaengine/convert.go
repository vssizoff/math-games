package luaengine

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"

	lua "github.com/yuin/gopher-lua"
)

const maxDepth = 64

// jsonToLua converts a decoded JSON value (nil, bool, float64, string,
// map[string]any, []any) into a fresh Lua value.
func jsonToLua(L *lua.LState, v any) lua.LValue {
	switch x := v.(type) {
	case nil:
		return lua.LNil
	case bool:
		return lua.LBool(x)
	case float64:
		return lua.LNumber(x)
	case json.Number:
		if f, err := x.Float64(); err == nil {
			return lua.LNumber(f)
		}
		return lua.LString(x.String())
	case string:
		return lua.LString(x)
	case []any:
		t := L.CreateTable(len(x), 0)
		for i, item := range x {
			t.RawSetInt(i+1, jsonToLua(L, item))
		}
		return t
	case map[string]any:
		t := L.CreateTable(0, len(x))
		for k, item := range x {
			t.RawSetString(k, jsonToLua(L, item))
		}
		return t
	default:
		// Support typed structs/maps/slices passed from Go (e.g. action requests)
		// by round-tripping through JSON into the canonical dynamic shapes.
		b, err := json.Marshal(x)
		if err != nil {
			return lua.LNil
		}
		var decoded any
		if err := json.Unmarshal(b, &decoded); err != nil {
			return lua.LNil
		}
		return jsonToLua(L, decoded)
	}
}

// luaToJSON converts a Lua value into a JSON-marshalable Go value.
// It rejects functions, userdata, goroutines, cycles, NaN/Inf and excessive depth.
func luaToJSON(v lua.LValue) (any, error) {
	return luaToJSONDepth(v, 0, map[*lua.LTable]bool{})
}

func luaToJSONDepth(v lua.LValue, depth int, visiting map[*lua.LTable]bool) (any, error) {
	if depth > maxDepth {
		return nil, fmt.Errorf("value nesting exceeds %d levels", maxDepth)
	}
	switch x := v.(type) {
	case *lua.LNilType:
		return nil, nil
	case lua.LBool:
		return bool(x), nil
	case lua.LNumber:
		f := float64(x)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, fmt.Errorf("number is not finite")
		}
		return f, nil
	case lua.LString:
		return string(x), nil
	case *lua.LTable:
		if visiting[x] {
			return nil, fmt.Errorf("cyclic table reference")
		}
		visiting[x] = true
		defer delete(visiting, x)

		// Collect keys to detect arrays: keys must be exactly integers 1..n.
		count := 0
		maxInt := 0
		arrayLike := true
		var keyErr error
		x.ForEach(func(k, val lua.LValue) {
			if keyErr != nil {
				return
			}
			count++
			switch kk := k.(type) {
			case lua.LNumber:
				f := float64(kk)
				if f != math.Trunc(f) || f < 1 {
					arrayLike = false
					return
				}
				if int(f) > maxInt {
					maxInt = int(f)
				}
			case lua.LString:
				arrayLike = false
			default:
				arrayLike = false
				keyErr = fmt.Errorf("unsupported table key type %s", k.Type().String())
			}
		})
		if keyErr != nil {
			return nil, keyErr
		}
		if count == 0 {
			return map[string]any{}, nil
		}
		if arrayLike && maxInt == count {
			arr := make([]any, maxInt)
			for i := 1; i <= maxInt; i++ {
				item, err := luaToJSONDepth(x.RawGetInt(i), depth+1, visiting)
				if err != nil {
					return nil, err
				}
				arr[i-1] = item
			}
			return arr, nil
		}
		obj := make(map[string]any, count)
		var convErr error
		x.ForEach(func(k, val lua.LValue) {
			if convErr != nil {
				return
			}
			var key string
			switch kk := k.(type) {
			case lua.LString:
				key = string(kk)
			case lua.LNumber:
				f := float64(kk)
				if f == math.Trunc(f) && math.Abs(f) < 1e15 {
					key = strconv.FormatInt(int64(f), 10)
				} else {
					key = strconv.FormatFloat(f, 'g', -1, 64)
				}
			default:
				convErr = fmt.Errorf("unsupported table key type %s", k.Type().String())
				return
			}
			item, err := luaToJSONDepth(val, depth+1, visiting)
			if err != nil {
				convErr = err
				return
			}
			obj[key] = item
		})
		if convErr != nil {
			return nil, convErr
		}
		return obj, nil
	default:
		return nil, fmt.Errorf("unsupported value type %s", v.Type().String())
	}
}
