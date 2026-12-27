//go:build !darwin || !cgo

package media

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

func readDarwinClipboardImage() ([]byte, error) {
	tmp, err := os.CreateTemp("", "voq_clip_in_*.img")
	if err != nil {
		return nil, err
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(tmpPath)

	jxa := fmt.Sprintf(`ObjC.import("AppKit");
ObjC.import("Foundation");
var pb = $.NSPasteboard.generalPasteboard;
var types = pb.types;
var typeSet = {};
for (var i = 0; i < types.count; i++) {
  typeSet[ObjC.unwrap(types.objectAtIndex(i))] = true;
}
var outPath = %q;
function writeData(nsData) {
  if (!nsData || nsData.isNil()) return false;
  return nsData.writeToFileAtomically(outPath, true);
}
var ok = false;
if (typeSet["public.png"]) ok = writeData(pb.dataForType("public.png"));
if (!ok && typeSet["public.jpeg"]) ok = writeData(pb.dataForType("public.jpeg"));
if (!ok && typeSet["com.compuserve.gif"]) ok = writeData(pb.dataForType("com.compuserve.gif"));
if (!ok && typeSet["org.webmproject.webp"]) ok = writeData(pb.dataForType("org.webmproject.webp"));
if (!ok && (typeSet["public.tiff"] || typeSet["NeXT TIFF v4.0 pasteboard type"] || typeSet["public.heic"] || typeSet["public.image"] || typeSet["com.trolltech.anymime.image--jpeg"])) {
  var img = $.NSImage.alloc.initWithPasteboard(pb);
  if (img && !img.isNil()) {
    var tiff = img.TIFFRepresentation;
    if (tiff && !tiff.isNil()) {
      var rep = $.NSBitmapImageRep.imageRepWithData(tiff);
      if (rep && !rep.isNil()) ok = writeData(rep.representationUsingTypeProperties($.NSBitmapImageFileTypePNG, $({})));
    }
  }
}
ok ? "OK" : "NO_IMAGE";`, tmpPath)
	out, err := exec.Command("osascript", "-l", "JavaScript", "-e", jxa).Output()
	if err != nil || strings.TrimSpace(string(out)) != "OK" {
		return nil, errors.New("no image in clipboard")
	}
	data, err := os.ReadFile(tmpPath)
	if err != nil || len(data) == 0 {
		return nil, errors.New("clipboard image empty")
	}
	return data, nil
}
