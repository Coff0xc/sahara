package canonical

import (
	"bytes"
	"strconv"
)

// AuditMessage emits exactly Marshal([]any{id, created, action, detail, previous})
// into caller-owned scratch space. The detail is a JSON string, not embedded
// JSON. Keep float and string encoding shared with the original writer.
func AuditMessage(buf *bytes.Buffer, id int, created float64, action, detail, previous string) error {
	buf.Reset()
	buf.WriteByte('[')
	buf.Write(strconv.AppendInt(buf.AvailableBuffer(), int64(id), 10))
	buf.WriteByte(',')
	if err := appendFloat(buf, created); err != nil {
		return err
	}
	for _, s := range []string{action, detail, previous} {
		buf.WriteByte(',')
		appendString(buf, s)
	}
	buf.WriteByte(']')
	return nil
}
