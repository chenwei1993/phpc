package main

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"phpc/bytecode"
)

// 内嵌字节码的文件尾魔数与格式：
//
//	[ph... 原 phpc 可执行文件][gob 字节码数据][8 字节大端长度][8 字节魔数 "PHPCBC01"]
//
// 程序启动时读取自身可执行文件末尾，若发现魔数则视为“已编译的 PHP 程序”直接运行，
// 否则按普通命令行工具（phpc）处理。
const magicLen = 8

var payloadMagic = []byte("PHPCBC01")

// BuildBinary 把字节码嵌入 phpc 自身可执行文件的副本，生成独立可执行文件。
func BuildBinary(bc *bytecode.Program, outPath string) error {
	// 序列化字节码
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(bc); err != nil {
		return fmt.Errorf("序列化字节码失败: %v", err)
	}
	payload := buf.Bytes()

	// 找到当前 phpc 可执行文件
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("无法定位 phpc 可执行文件: %v", err)
	}
	src, err := os.Open(self)
	if err != nil {
		return fmt.Errorf("无法打开 phpc 可执行文件: %v", err)
	}
	defer src.Close()

	// 目标文件：如果与当前可执行文件相同（不应发生）则报错
	absOut := outPath
	if samePath(self, outPath) {
		return fmt.Errorf("输出文件不能是 phpc 本身")
	}
	// 自动创建输出目录
	if dir := filepath.Dir(absOut); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return fmt.Errorf("无法创建输出目录: %v", err)
		}
	}
	dst, err := os.Create(absOut)
	if err != nil {
		return fmt.Errorf("无法创建输出文件: %v", err)
	}
	defer dst.Close()

	// 复制 phpc 本体（去掉可能已存在的旧尾部）
	if _, err := io.Copy(dst, src); err != nil {
		return fmt.Errorf("复制 phpc 本体失败: %v", err)
	}

	// 追加：字节码 + 长度 + 魔数
	if _, err := dst.Write(payload); err != nil {
		return err
	}
	var lenBuf [8]byte
	binary.BigEndian.PutUint64(lenBuf[:], uint64(len(payload)))
	if _, err := dst.Write(lenBuf[:]); err != nil {
		return err
	}
	if _, err := dst.Write(payloadMagic); err != nil {
		return err
	}
	if err := dst.Sync(); err != nil {
		return err
	}
	// 设置可执行权限（非 Windows 平台）
	_ = os.Chmod(absOut, 0755)
	return nil
}

// samePath 判断两个路径是否指向同一文件。
func samePath(a, b string) bool {
	ai, err1 := os.Stat(a)
	bi, err2 := os.Stat(b)
	if err1 != nil || err2 != nil {
		return false
	}
	return os.SameFile(ai, bi)
}

// extractPayload 尝试从给定文件读取内嵌的字节码。找不到返回 nil, nil。
func extractPayload(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := st.Size()
	if size < magicLen+8 {
		return nil, nil
	}
	// 读取末尾魔数
	tail := make([]byte, magicLen)
	if _, err := f.ReadAt(tail, size-magicLen); err != nil {
		return nil, nil
	}
	if !bytes.Equal(tail, payloadMagic) {
		return nil, nil
	}
	// 读取长度
	lenBuf := make([]byte, 8)
	if _, err := f.ReadAt(lenBuf, size-magicLen-8); err != nil {
		return nil, nil
	}
	n := int64(binary.BigEndian.Uint64(lenBuf))
	if n <= 0 || n > size-magicLen-8 {
		return nil, fmt.Errorf("内嵌字节码长度无效")
	}
	// 读取字节码
	data := make([]byte, n)
	if _, err := f.ReadAt(data, size-magicLen-8-n); err != nil {
		return nil, err
	}
	return data, nil
}

// loadEmbedded 尝试加载当前可执行文件内嵌的字节码程序。
func loadEmbedded() (*bytecode.Program, bool) {
	self, err := os.Executable()
	if err != nil {
		return nil, false
	}
	data, err := extractPayload(self)
	if err != nil || data == nil {
		return nil, false
	}
	var bc bytecode.Program
	if err := gob.NewDecoder(bytes.NewReader(data)).Decode(&bc); err != nil {
		fmt.Fprintln(os.Stderr, "无法解码内嵌字节码:", err)
		return nil, false
	}
	return &bc, true
}
