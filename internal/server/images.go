package server

import (
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"strings"

	"github.com/wsw/codex-gateway/internal/config"
	"github.com/wsw/codex-gateway/internal/feature"
	"github.com/wsw/codex-gateway/internal/httpx"
	gatewayproxy "github.com/wsw/codex-gateway/internal/proxy"
)

var errInvalidImages = errors.New("invalid Images request")

func writeInvalidImages(w http.ResponseWriter, r *http.Request) {
	httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_images_request", "图片请求无效，请检查模型、提示词、流式参数和编辑用的原图")
}

func checkImageMediaType(w http.ResponseWriter, r *http.Request, path string) bool {
	if r.URL.RawQuery != "" {
		httpx.WriteError(w, r, http.StatusBadRequest, "invalid_request_error", "invalid_query", "Images 接口不支持查询参数")
		return false
	}
	media, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	multipartEdit := path == gatewayproxy.ImagesEditsPath && media == "multipart/form-data" && params["boundary"] != ""
	if err != nil || len(r.Header.Values("Content-Type")) != 1 || (media != "application/json" && !multipartEdit) || r.Header.Get("Content-Encoding") != "" {
		httpx.WriteError(w, r, http.StatusUnsupportedMediaType, "invalid_request_error", "unsupported_media_type", "请使用 JSON，编辑图片也可使用 multipart/form-data")
		return false
	}
	return true
}

func spoolImages(file *os.File, src io.Reader, r *http.Request) (requestRouting, int64, error) {
	media, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media == "multipart/form-data" {
		routing, err := spoolImageParts(file, src, params["boundary"])
		if err != nil {
			var sizeErr *http.MaxBytesError
			var fileErr *os.PathError
			if !errors.As(err, &sizeErr) && !errors.As(err, &fileErr) {
				err = errInvalidImages
			}
			return requestRouting{}, 0, err
		}
		size, err := file.Seek(0, io.SeekCurrent)
		return routing, size, err
	}
	size, err := io.Copy(file, src)
	if err != nil {
		return requestRouting{}, 0, err
	}
	routing, err := scanRoutingObject(io.NewSectionReader(file, 0, size), false, true)
	if err != nil {
		return requestRouting{}, 0, errInvalidImages
	}
	routing.imageStream, err = feature.ImageStream(io.NewSectionReader(file, 0, size), r.URL.Path == gatewayproxy.ImagesEditsPath)
	if err != nil {
		return requestRouting{}, 0, errInvalidImages
	}
	return routing, size, nil
}

func (routing *requestRouting) writeImageModel(file *os.File, dst io.Writer, model string) error {
	if !validModel(model) {
		return errInvalidImages
	}
	start, err := file.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	routing.Model, routing.modelStart, routing.modelEnd = model, start, start+int64(len(model))
	_, err = io.WriteString(dst, model)
	return err
}

// Rebuild the multipart envelope once, directly in the bounded request spool.
// This records the exact model offset for user aliases regardless of field
// order. The multipart parser never buffers whole files or creates temp files.
func spoolImageParts(file *os.File, src io.Reader, boundary string) (requestRouting, error) {
	var routing requestRouting
	reader := multipart.NewReader(src, boundary)
	writer := multipart.NewWriter(file)
	if err := writer.SetBoundary(boundary); err != nil {
		return routing, err
	}
	seen := make(map[string]bool)
	// Match the default Go multipart form part limit used upstream.
	const maxParts = 1000
	count := 0
	for {
		part, err := reader.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return routing, err
		}
		count++
		if count > maxParts || len(part.Header.Values("Content-Disposition")) != 1 || len(part.Header.Values("Content-Transfer-Encoding")) != 0 {
			return routing, errInvalidImages
		}
		name := part.FormName()
		image := name == "image" || name == "image[]"
		upload := image || name == "mask"
		if upload != (part.FileName() != "") || name == "file_id" || name == "images" || name == "service_tier" {
			return routing, errInvalidImages
		}
		if image {
			if name == "image" && seen["image[]"] || name == "image[]" && seen["image"] {
				return routing, errInvalidImages
			}
		} else if !validModel(name) || strings.ContainsAny(name, ".:") || strings.ToLower(name) != name || seen[name] {
			return routing, errInvalidImages
		}
		seen[name] = true
		dst, err := writer.CreatePart(part.Header)
		if err != nil {
			return routing, err
		}
		switch name {
		case "model", "stream", "prompt":
			limit := int64(128)
			if name == "prompt" {
				limit = 256 << 10
			}
			raw, err := io.ReadAll(io.LimitReader(part, limit+1))
			if err != nil {
				return routing, err
			}
			if int64(len(raw)) > limit || len(raw) == 0 {
				return routing, errInvalidImages
			}
			value := string(raw)
			switch name {
			case "model":
				if err := routing.writeImageModel(file, dst, value); err != nil {
					return routing, err
				}
				continue
			case "stream":
				if value != "true" && value != "false" {
					return routing, errInvalidImages
				}
				routing.imageStream = value == "true"
			case "prompt":
				if strings.TrimSpace(value) == "" {
					return routing, errInvalidImages
				}
			}
			if _, err = dst.Write(raw); err != nil {
				return routing, err
			}
		default:
			size, err := io.Copy(dst, part)
			if err != nil {
				return routing, err
			}
			if upload && size == 0 {
				return routing, errInvalidImages
			}
		}
	}
	if _, err := io.Copy(io.Discard, src); err != nil {
		return routing, err
	}
	if !seen["prompt"] || !(seen["image"] || seen["image[]"]) {
		return routing, errInvalidImages
	}
	if !seen["model"] {
		if count == maxParts {
			return routing, errInvalidImages
		}
		dst, err := writer.CreateFormField("model")
		if err != nil {
			return routing, err
		}
		if err := routing.writeImageModel(file, dst, config.DefaultImageModel); err != nil {
			return routing, err
		}
	}
	return routing, writer.Close()
}
