// Package value 提供 PHP 内置常量的定义（编译期与运行期共用）。
package value

import "math"

// BuiltinConst 返回 PHP 内置常量的值，第二个返回值表示是否存在。
func BuiltinConst(name string) (any, bool) {
	v, ok := builtinConsts[name]
	return v, ok
}

// BuiltinConsts 返回全部内置常量的副本。
func BuiltinConsts() map[string]any {
	out := make(map[string]any, len(builtinConsts))
	for k, v := range builtinConsts {
		out[k] = v
	}
	return out
}

var builtinConsts = map[string]any{
	// 语言相关
	"PHP_EOL":            "\n",
	"PHP_INT_MAX":        int64(math.MaxInt64),
	"PHP_INT_MIN":        int64(math.MinInt64),
	"PHP_INT_SIZE":       int64(8),
	"PHP_VERSION":        "8.3.0-phpc",
	"PHP_MAJOR_VERSION":  int64(8),
	"PHP_OS":             "WINNT",
	"PHP_OS_FAMILY":      "Windows",
	"DIRECTORY_SEPARATOR": "/",
	"PATH_SEPARATOR":     ";",
	// 数学
	"M_PI":    math.Pi,
	"M_E":     math.E,
	"NAN":     math.NaN(),
	"INF":     math.Inf(1),
	// 错误级别
	"E_ERROR":              int64(1),
	"E_WARNING":            int64(2),
	"E_PARSE":              int64(4),
	"E_NOTICE":             int64(8),
	"E_ALL":                int64(32767),
	"E_STRICT":             int64(2048),
	"E_DEPRECATED":         int64(8192),
	// 排序与比较
	"SORT_REGULAR":  int64(0),
	"SORT_NUMERIC":  int64(1),
	"SORT_STRING":   int64(2),
	"SORT_ASC":      int64(4),
	"SORT_DESC":     int64(3),
	"SORT_LOCALE_STRING": int64(5),
	"SORT_NATURAL":  int64(6),
	// 字符串填充
	"STR_PAD_RIGHT": int64(1),
	"STR_PAD_LEFT":  int64(0),
	"STR_PAD_BOTH":  int64(2),
	// HTML 转义
	"ENT_COMPAT":     int64(2),
	"ENT_QUOTES":     int64(3),
	"ENT_NOQUOTES":   int64(0),
	"ENT_HTML401":    int64(0),
	"ENT_SUBSTITUTE": int64(8),
	// 取整模式
	"PHP_ROUND_HALF_UP":   int64(1),
	"PHP_ROUND_HALF_DOWN": int64(2),
	"PHP_ROUND_HALF_EVEN": int64(3),
	"PHP_ROUND_HALF_ODD":  int64(4),
	// JSON 选项
	"JSON_PRETTY_PRINT":     int64(128),
	"JSON_UNESCAPED_SLASHES": int64(64),
	"JSON_UNESCAPED_UNICODE": int64(256),
	"JSON_THROW_ON_ERROR":   int64(4194304),
	// 数组相关
	"COUNT_NORMAL":           int64(0),
	"COUNT_RECURSIVE":        int64(1),
	"ARRAY_FILTER_USE_BOTH":  int64(1),
	"ARRAY_FILTER_USE_KEY":   int64(2),
	// 文件相关
	"FILE_APPEND": int64(8),
	"LOCK_EX":     int64(2),
	"SEEK_SET":    int64(0),
	"SEEK_CUR":    int64(1),
	"SEEK_END":    int64(2),
	// pathinfo 选项
	"PATHINFO_DIRNAME":   int64(1),
	"PATHINFO_BASENAME":  int64(2),
	"PATHINFO_EXTENSION": int64(4),
	"PATHINFO_FILENAME":  int64(8),
	// 正则
	"PREG_OFFSET_CAPTURE": int64(256),
	"PREG_SET_ORDER":      int64(2),
	"PREG_SPLIT_NO_EMPTY": int64(1),
	"PREG_SPLIT_DELIM_CAPTURE": int64(2),
	// 其他
	"PHP_URL_SCHEME":   int64(0),
	"PHP_URL_HOST":     int64(1),
	"PHP_URL_PORT":     int64(2),
	"PHP_URL_USER":     int64(3),
	"PHP_URL_PASS":     int64(4),
	"PHP_URL_PATH":     int64(5),
	"PHP_URL_QUERY":    int64(6),
	"PHP_URL_FRAGMENT": int64(7),
}
