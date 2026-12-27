package media

import (
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var (
	// ErrEncryptedPDF indicates the PDF is password-protected/encrypted and cannot be sanitized.
	ErrEncryptedPDF = errors.New("pdf is encrypted and cannot be verified/sanitized")
	// ErrUnparseablePDF indicates the PDF structure could not be parsed cleanly.
	ErrUnparseablePDF = errors.New("pdf structure could not be parsed cleanly")
)

const maxObjStmDecompressedBytes = 32 * 1024 * 1024

var dangerousPDFKeys = map[string]bool{
	"/JS":            true,
	"/JavaScript":    true,
	"/OpenAction":    true,
	"/AA":            true,
	"/Launch":        true,
	"/GoToR":         true,
	"/GoToE":         true,
	"/SubmitForm":    true,
	"/ImportData":    true,
	"/RichMedia":     true,
	"/3D":            true,
	"/XFA":           true,
	"/EmbeddedFiles": true,
	"/URI":           true,
}

type pdfObject struct {
	num  int
	gen  int
	body []byte
}

var pdfObjHeaderRe = regexp.MustCompile(`(?m)(?:^|[\r\n])\s*(\d+)\s+(\d+)\s+obj\b`)

// SanitizePDF performs object-level sanitization on a PDF byte slice:
// - Rejects encrypted PDFs (marking verified=false)
// - Expands /ObjStm compressed object streams (FlateDecode)
// - Decodes #XX hex-escaped PDF names and strips dangerous active/network keys
// - Rebuilds a clean PDF with a fresh xref table, preserving fonts and vector text.
func SanitizePDF(data []byte) ([]byte, bool, error) {
	if !bytes.HasPrefix(bytes.TrimLeft(data, "\xef\xbb\xbf \t\r\n"), []byte("%PDF-")) {
		return nil, false, ErrUnparseablePDF
	}
	if containsEncryptedMarker(data) {
		return data, false, ErrEncryptedPDF
	}

	objs, rootRef, err := parsePDFObjects(data)
	if err != nil || len(objs) == 0 {
		return data, false, ErrUnparseablePDF
	}

	// Expand /ObjStm streams into regular indirect objects and check for /Encrypt inside them.
	expanded := make(map[int]pdfObject, len(objs))
	for _, o := range objs {
		if isObjStm(o.body) {
			subObjs, err := expandObjStm(o.body)
			if err != nil {
				return data, false, ErrUnparseablePDF
			}
			for _, sub := range subObjs {
				if containsEncryptedMarker(sub.body) {
					return data, false, ErrEncryptedPDF
				}
				expanded[sub.num] = sub
			}
			continue
		}
		if containsEncryptedMarker(o.body) {
			return data, false, ErrEncryptedPDF
		}
		expanded[o.num] = o
	}

	// Sanitize each object's dictionary/body.
	nums := make([]int, 0, len(expanded))
	for num, o := range expanded {
		o.body = stripDangerousPDFKeys(o.body)
		expanded[num] = o
		nums = append(nums, num)
	}
	sort.Ints(nums)

	if rootRef == "" {
		rootRef = inferRootRef(expanded, nums)
	}
	if rootRef == "" {
		return data, false, ErrUnparseablePDF
	}

	rebuilt := rebuildPDF(expanded, nums, rootRef)
	return rebuilt, true, nil
}

func containsEncryptedMarker(b []byte) bool {
	// Check both raw /Encrypt and hex-escaped forms by scanning PDF names
	for i := 0; i < len(b); i++ {
		if b[i] == '/' {
			name, _ := readPDFName(b, i)
			if name == "/Encrypt" {
				return true
			}
		}
	}
	return false
}

func parsePDFObjects(data []byte) ([]pdfObject, string, error) {
	matches := pdfObjHeaderRe.FindAllSubmatchIndex(data, -1)
	if len(matches) == 0 {
		return nil, "", ErrUnparseablePDF
	}

	var objs []pdfObject
	for idx, m := range matches {
		num, _ := strconv.Atoi(string(data[m[2]:m[3]]))
		gen, _ := strconv.Atoi(string(data[m[4]:m[5]]))
		bodyStart := m[1]
		searchEnd := len(data)
		if idx+1 < len(matches) {
			searchEnd = matches[idx+1][0]
		}
		endIdx := bytes.LastIndex(data[bodyStart:searchEnd], []byte("endobj"))
		if endIdx < 0 {
			continue
		}
		body := bytes.TrimSpace(data[bodyStart : bodyStart+endIdx])
		objs = append(objs, pdfObject{num: num, gen: gen, body: body})
	}

	rootRef := ""
	if trIdx := bytes.LastIndex(data, []byte("trailer")); trIdx >= 0 {
		tr := data[trIdx:]
		reRoot := regexp.MustCompile(`/Root\s+(\d+\s+\d+\s+R)`)
		if rm := reRoot.FindSubmatch(tr); len(rm) == 2 {
			rootRef = string(rm[1])
		}
	}
	return objs, rootRef, nil
}

func inferRootRef(expanded map[int]pdfObject, nums []int) string {
	for _, n := range nums {
		b := expanded[n].body
		if hasPDFNameValue(b, "/Type", "/Catalog") {
			return fmt.Sprintf("%d %d R", expanded[n].num, expanded[n].gen)
		}
	}
	return ""
}

func hasPDFNameValue(b []byte, key, val string) bool {
	for i := 0; i < len(b); i++ {
		if b[i] == '/' {
			k, next := readPDFName(b, i)
			if k == key {
				j := skipPDFWS(b, next)
				if j < len(b) && b[j] == '/' {
					v, _ := readPDFName(b, j)
					if v == val {
						return true
					}
				}
			}
			i = next - 1
		}
	}
	return false
}

func isObjStm(body []byte) bool {
	return hasPDFNameValue(body, "/Type", "/ObjStm")
}

func expandObjStm(body []byte) ([]pdfObject, error) {
	// Split dictionary from stream payload
	streamIdx := bytes.Index(body, []byte("stream"))
	if streamIdx < 0 {
		return nil, ErrUnparseablePDF
	}
	dict := body[:streamIdx]
	nVal := extractPDFInt(dict, "/N")
	firstVal := extractPDFInt(dict, "/First")
	if nVal <= 0 || firstVal <= 0 {
		return nil, ErrUnparseablePDF
	}

	payloadStart := streamIdx + len("stream")
	if payloadStart < len(body) && body[payloadStart] == '\r' {
		payloadStart++
	}
	if payloadStart < len(body) && body[payloadStart] == '\n' {
		payloadStart++
	}
	endStreamIdx := bytes.LastIndex(body[payloadStart:], []byte("endstream"))
	if endStreamIdx < 0 {
		return nil, ErrUnparseablePDF
	}
	rawStream := bytes.TrimRight(body[payloadStart:payloadStart+endStreamIdx], "\r\n")

	var decompressed []byte
	if hasPDFNameValue(dict, "/Filter", "/FlateDecode") {
		zr, err := zlib.NewReader(bytes.NewReader(rawStream))
		if err != nil {
			return nil, err
		}
		defer zr.Close()
		decompressed, err = io.ReadAll(io.LimitReader(zr, maxObjStmDecompressedBytes+1))
		if err != nil || int64(len(decompressed)) > maxObjStmDecompressedBytes {
			return nil, ErrUnparseablePDF
		}
	} else {
		decompressed = rawStream
	}

	if firstVal > len(decompressed) {
		return nil, ErrUnparseablePDF
	}
	headerFields := strings.Fields(string(decompressed[:firstVal]))
	if len(headerFields) < nVal*2 {
		return nil, ErrUnparseablePDF
	}

	type entry struct {
		num int
		off int
	}
	entries := make([]entry, 0, nVal)
	for i := 0; i < nVal; i++ {
		num, err1 := strconv.Atoi(headerFields[i*2])
		off, err2 := strconv.Atoi(headerFields[i*2+1])
		if err1 != nil || err2 != nil || off < 0 || firstVal+off > len(decompressed) {
			return nil, ErrUnparseablePDF
		}
		entries = append(entries, entry{num: num, off: off})
	}

	out := make([]pdfObject, 0, len(entries))
	for i, e := range entries {
		start := firstVal + e.off
		end := len(decompressed)
		if i+1 < len(entries) {
			nextStart := firstVal + entries[i+1].off
			if nextStart >= start && nextStart <= len(decompressed) {
				end = nextStart
			}
		}
		out = append(out, pdfObject{
			num:  e.num,
			gen:  0,
			body: bytes.TrimSpace(decompressed[start:end]),
		})
	}
	return out, nil
}

func extractPDFInt(dict []byte, key string) int {
	for i := 0; i < len(dict); i++ {
		if dict[i] == '/' {
			k, next := readPDFName(dict, i)
			if k == key {
				j := skipPDFWS(dict, next)
				end := j
				for end < len(dict) && dict[end] >= '0' && dict[end] <= '9' {
					end++
				}
				if end > j {
					v, _ := strconv.Atoi(string(dict[j:end]))
					return v
				}
			}
			i = next - 1
		}
	}
	return -1
}

// stripDangerousPDFKeys removes dangerous key-value pairs from PDF dictionaries
// while leaving stream payloads and safe dictionary entries intact.
func stripDangerousPDFKeys(body []byte) []byte {
	streamIdx := bytes.Index(body, []byte("stream"))
	dictPart := body
	var streamSuffix []byte
	if streamIdx >= 0 {
		dictPart = body[:streamIdx]
		streamSuffix = body[streamIdx:]
	}

	cleaned := sanitizePDFRegion(dictPart, false)
	if streamSuffix != nil {
		var out bytes.Buffer
		out.Write(cleaned)
		out.Write(streamSuffix)
		return out.Bytes()
	}
	return cleaned
}

func sanitizePDFRegion(b []byte, inDict bool) []byte {
	var out bytes.Buffer
	out.Grow(len(b))
	i := 0
	expectValue := false

	for i < len(b) {
		c := b[i]
		if isPDFWS(c) {
			out.WriteByte(c)
			i++
			continue
		}
		if c == '%' {
			end := i
			for end < len(b) && b[end] != '\n' && b[end] != '\r' {
				end++
			}
			out.Write(b[i:end])
			i = end
			continue
		}
		if c == '<' && i+1 < len(b) && b[i+1] == '<' {
			end := skipPDFBalanced(b, i, "<<", ">>")
			inner := b[i+2 : maxInt(i+2, end-2)]
			out.WriteString("<<")
			out.Write(sanitizePDFRegion(inner, true))
			out.WriteString(">>")
			i = end
			expectValue = false
			continue
		}
		if c == '[' {
			end := skipPDFArray(b, i)
			inner := b[i+1 : maxInt(i+1, end-1)]
			out.WriteByte('[')
			out.Write(sanitizePDFRegion(inner, false))
			out.WriteByte(']')
			i = end
			expectValue = false
			continue
		}
		if inDict && !expectValue && c == '/' {
			name, next := readPDFName(b, i)
			if dangerousPDFKeys[name] {
				valStart := skipPDFWS(b, next)
				valEnd := skipPDFValue(b, valStart)
				i = valEnd
				continue
			}
			out.Write(b[i:next])
			i = next
			expectValue = true
			continue
		}

		// Write one PDF value token (or scalar)
		valEnd := skipPDFValue(b, i)
		if valEnd <= i {
			out.WriteByte(b[i])
			i++
		} else {
			if inDict && expectValue && b[i] == '/' {
				valName, _ := readPDFName(b, i)
				if dangerousPDFKeys[valName] {
					out.WriteString("/None")
					i = valEnd
					expectValue = false
					continue
				}
			}
			out.Write(b[i:valEnd])
			i = valEnd
		}
		if inDict {
			expectValue = false
		}
	}
	return out.Bytes()
}

// readPDFName parses a PDF /Name token starting at idx and decodes #XX hex escapes.
func readPDFName(b []byte, idx int) (string, int) {
	if idx >= len(b) || b[idx] != '/' {
		return "", idx
	}
	var sb strings.Builder
	sb.WriteByte('/')
	i := idx + 1
	for i < len(b) {
		c := b[i]
		if isPDFDelimiter(c) || isPDFWS(c) {
			break
		}
		if c == '#' && i+2 < len(b) {
			if v, err := strconv.ParseUint(string(b[i+1:i+3]), 16, 8); err == nil {
				sb.WriteByte(byte(v))
				i += 3
				continue
			}
		}
		sb.WriteByte(c)
		i++
	}
	return sb.String(), i
}

func skipPDFValue(b []byte, idx int) int {
	if idx >= len(b) {
		return idx
	}
	switch b[idx] {
	case '<':
		if idx+1 < len(b) && b[idx+1] == '<' {
			return skipPDFBalanced(b, idx, "<<", ">>")
		}
		return skipPDFHexString(b, idx)
	case '[':
		return skipPDFArray(b, idx)
	case '(':
		return skipPDFLiteralString(b, idx)
	case '/':
		_, next := readPDFName(b, idx)
		return next
	default:
		// Check for indirect reference "N G R" or scalar token
		t1End := skipPDFToken(b, idx)
		j := skipPDFWS(b, t1End)
		t2End := skipPDFToken(b, j)
		if t2End > j && isDigits(b[idx:t1End]) && isDigits(b[j:t2End]) {
			k := skipPDFWS(b, t2End)
			if k < len(b) && b[k] == 'R' && (k+1 >= len(b) || isPDFWS(b[k+1]) || isPDFDelimiter(b[k+1])) {
				return k + 1
			}
		}
		return t1End
	}
}

func skipPDFBalanced(b []byte, idx int, openSeq, closeSeq string) int {
	depth := 0
	i := idx
	for i < len(b) {
		if b[i] == '(' {
			i = skipPDFLiteralString(b, i)
			continue
		}
		if i+len(openSeq) <= len(b) && string(b[i:i+len(openSeq)]) == openSeq {
			depth++
			i += len(openSeq)
			continue
		}
		if i+len(closeSeq) <= len(b) && string(b[i:i+len(closeSeq)]) == closeSeq {
			depth--
			i += len(closeSeq)
			if depth <= 0 {
				return i
			}
			continue
		}
		i++
	}
	return len(b)
}

func skipPDFArray(b []byte, idx int) int {
	depth := 0
	i := idx
	for i < len(b) {
		switch b[i] {
		case '(':
			i = skipPDFLiteralString(b, i)
		case '[':
			depth++
			i++
		case ']':
			depth--
			i++
			if depth <= 0 {
				return i
			}
		default:
			i++
		}
	}
	return len(b)
}

func skipPDFLiteralString(b []byte, idx int) int {
	depth := 0
	i := idx
	for i < len(b) {
		c := b[i]
		if c == '\\' {
			i += 2
			continue
		}
		if c == '(' {
			depth++
		} else if c == ')' {
			depth--
			if depth <= 0 {
				return i + 1
			}
		}
		i++
	}
	return len(b)
}

func skipPDFHexString(b []byte, idx int) int {
	i := idx + 1
	for i < len(b) {
		if b[i] == '>' {
			return i + 1
		}
		i++
	}
	return len(b)
}

func skipPDFToken(b []byte, idx int) int {
	i := idx
	for i < len(b) && !isPDFWS(b[i]) && !isPDFDelimiter(b[i]) {
		i++
	}
	return i
}

func skipPDFWS(b []byte, idx int) int {
	i := idx
	for i < len(b) && isPDFWS(b[i]) {
		i++
	}
	return i
}

func isPDFWS(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\f' || c == 0
}

func isPDFDelimiter(c byte) bool {
	switch c {
	case '(', ')', '<', '>', '[', ']', '{', '}', '/', '%':
		return true
	default:
		return false
	}
}

func isDigits(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	for _, c := range b {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func rebuildPDF(expanded map[int]pdfObject, nums []int, rootRef string) []byte {
	var out bytes.Buffer
	out.WriteString("%PDF-1.7\n%\xe2\xe3\xcf\xd3\n")

	maxNum := 0
	offsets := make(map[int]int, len(nums))
	for _, n := range nums {
		if n > maxNum {
			maxNum = n
		}
		o := expanded[n]
		offsets[n] = out.Len()
		fmt.Fprintf(&out, "%d %d obj\n", o.num, o.gen)
		out.Write(o.body)
		out.WriteString("\nendobj\n")
	}

	xrefOff := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n", maxNum+1)
	out.WriteString("0000000000 65535 f \n")
	for i := 1; i <= maxNum; i++ {
		if off, ok := offsets[i]; ok {
			fmt.Fprintf(&out, "%010d %05d n \n", off, expanded[i].gen)
		} else {
			out.WriteString("0000000000 65535 f \n")
		}
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root %s >>\nstartxref\n%d\n%%%%EOF\n",
		maxNum+1, rootRef, xrefOff)
	return out.Bytes()
}
