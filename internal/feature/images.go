package feature

import "io"

// ImageStream validates the Images JSON envelope and returns the stream flag.
// The gateway does not own a Files API. Account-bound file IDs cannot safely
// travel across supplier or OAuth accounts, so only inline/URL inputs are used.
func ImageStream(r io.Reader, edit bool) (bool, error) {
	var stream, prompt, image bool
	err := scanRequest(r, "images", func(key string, v value) error {
		switch key {
		case "prompt":
			prompt = v.kind == '"' && v.nonempty
		case "stream":
			if v.kind != 't' && v.kind != 'f' {
				return errInvalidRequest
			}
			stream = v.kind == 't'
		case "file_id":
			return errInvalidRequest
		case "images", "mask":
			ref := v.fields["image_url"]
			if !edit || ref.kind != '"' || !ref.nonempty || v.has("file_id") {
				return errInvalidRequest
			}
			if key == "images" {
				image = true
			}
		}
		return nil
	})
	if err != nil || !prompt || edit && !image {
		return false, errInvalidRequest
	}
	return stream, nil
}
