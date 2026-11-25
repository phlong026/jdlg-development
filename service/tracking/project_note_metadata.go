package tracking

import "unicode/utf16"

// Project metadata limits use UTF-16 code units, matching JavaScript .length
// and the official weui-miniprogram maxlength validator (not its bytelength
// rule). A BMP character counts as one; supplementary characters count as two.
// This is deliberately not a byte, code-point or grapheme-cluster limit.
// The HTTP route separately retains its 128 KiB request-body bound.
func projectNoteMetadataLength(value string) int {
	length := 0
	for _, char := range value {
		length += utf16.RuneLen(char)
	}
	return length
}

func projectNoteValidateMetadata(name, location, style string, area float64, floors int) error {
	if name == "" {
		return fail(400, "请填写项目名称")
	}
	if projectNoteMetadataLength(name) > 100 {
		return fail(400, "项目名称最多100个字符")
	}
	if projectNoteMetadataLength(location) > 200 {
		return fail(400, "项目地点最多200个字符")
	}
	if projectNoteMetadataLength(style) > 100 {
		return fail(400, "建筑风格最多100个字符")
	}
	if !projectNoteValidArea(area) {
		return fail(400, "建筑面积须为0至10000000的数值")
	}
	if floors < 0 || floors > 1000 {
		return fail(400, "层数须为0至1000的整数")
	}
	return nil
}
