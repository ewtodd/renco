package tools

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	xdraw "golang.org/x/image/draw"

	"github.com/ewtodd/son-of-anton/daemon/internal/provider"
)

// ImageGen is where generate_image makes its pictures: an OpenAI-compatible
// images endpoint (BaseURL, ending in /v1), its key and model, and Dir, which
// holds one directory of pictures per session.
type ImageGen struct {
	BaseURL, APIKey, Model string
	Dir                    string
}

// GenerateImage is the generate_image tool. It is not in Builtin: an instance
// has it only when [images] names a model.
func GenerateImage(g ImageGen) Tool { return generateImageTool{g} }

type generateImageTool struct{ g ImageGen }

const (
	imageTimeout = 5 * time.Minute
	imageMinSide = 256
	imageMaxSide = 2048
	imageMaxN    = 4
	// imageMaxInputs is the most pictures one edit takes (Qwen-Image 2.1's).
	imageMaxInputs = 10
	// imageEditArea is the pixel count an edit's default size aims at.
	imageEditArea = 1024 * 1024
	// imageViewSide is the long side, at most, of the copy attached for the
	// model to look at.
	imageViewSide = 1024
	imageBodyMax  = 256 << 20
	imageErrorMax = 500
)

func (generateImageTool) Schema() provider.Tool {
	return provider.Tool{Type: "function", Function: provider.ToolFunction{
		Name: "generate_image",
		Description: "Make pictures from a text description, or change existing ones. Describe everything the picture should " +
			"show (subject, setting, style, any text in it). To change pictures, list them in `images` and say in the prompt " +
			"what to change: a picture the user sent is named by the path in its [Attachment ...] note, one you made by its name. " +
			"Each picture is saved as a PNG. In a chat it arrives there on its own, as an attachment: just tell the user it is there. " +
			"Elsewhere the result gives each file's path. When this session's model takes images, a copy is attached " +
			"to the result for you to look at.",
		Parameters: json.RawMessage(`{
  "type": "object",
  "properties": {
    "prompt": {"type": "string", "description": "What the picture shows, described in full; for a change, what to change."},
    "images": {"type": "array", "items": {"type": "string"}, "maxItems": 10, "description": "Pictures to change, 1 to 10: the stored path of one the user sent (from its [Attachment ...] note), or the name or path of one made in this session. Leave it out to make a new picture."},
    "size": {"type": "string", "description": "WIDTHxHEIGHT in pixels, 256 to 2048 a side. Default 1024x1024, or for a change the last picture's shape at about that area; larger pictures take longer."},
    "n": {"type": "integer", "minimum": 1, "maximum": 4, "description": "How many pictures to make, 1 to 4. Default 1."},
    "seed": {"type": "integer", "description": "The seed to draw with: the same prompt and seed make the same picture again. The result gives each picture's seed."}
  },
  "required": ["prompt"]
}`),
	}}
}

// generatedImage is one data[] entry of the images API's answer.
type generatedImage struct {
	B64     string `json:"b64_json"`
	URL     string `json:"url"`
	Seed    *int64 `json:"seed"`
	Revised string `json:"revised_prompt"`
}

// madeImage is a picture ready to save: its PNG bytes and its pixels.
type madeImage struct {
	png  []byte
	img  image.Image
	from generatedImage
}

func (t generateImageTool) Run(ctx context.Context, env *Env, raw json.RawMessage) (string, error) {
	var a struct {
		Prompt string   `json:"prompt"`
		Images []string `json:"images"`
		Size   string   `json:"size"`
		N      *int     `json:"n"`
		Seed   *int64   `json:"seed"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return errorResult("invalid arguments: " + err.Error()), nil
	}
	n := 1
	if a.N != nil {
		n = *a.N
	}
	if len(a.Images) > imageMaxInputs {
		return errorResult(fmt.Sprintf("at most %d pictures can be changed at once; got %d", imageMaxInputs, len(a.Images))), nil
	}
	var inputs [][]byte
	for _, ref := range a.Images {
		data, err := t.picture(env, ref)
		if err != nil {
			return errorResult(fmt.Sprintf("images: %q: %v", ref, err)), nil
		}
		inputs = append(inputs, data)
	}
	pics, err := t.g.Generate(ctx, env.SessionID, ImageRequest{Prompt: a.Prompt, Size: a.Size, N: n, Seed: a.Seed, Inputs: inputs})
	if err != nil {
		return errorResult(err.Error()), nil
	}

	chat := env.SendFile != nil
	entries := make([]map[string]any, len(pics))
	for i, p := range pics {
		e := map[string]any{"size": fmt.Sprintf("%dx%d", p.Width, p.Height)}
		if chat {
			e["name"] = filepath.Base(p.Path)
		} else {
			e["path"] = p.Path
		}
		if p.Seed != nil {
			e["seed"] = *p.Seed
		}
		if p.Revised != "" {
			e["revised_prompt"] = p.Revised
		}
		entries[i] = e
	}
	if chat {
		for i, p := range pics {
			if err := env.SendFile(ctx, "", filepath.Base(p.Path), "image/png", p.PNG); err != nil {
				return errorResult(fmt.Sprintf("the picture was made, but sending it to the chat failed (%d of %d sent): %v",
					i, len(pics), err)), nil
			}
		}
	}
	attached := 0
	if env.Vision && env.Attach != nil {
		for _, p := range pics {
			view, err := viewCopy(p.img)
			if err != nil {
				break
			}
			if _, err := env.Attach.Add(ctx, "image/jpeg", strings.TrimSuffix(filepath.Base(p.Path), ".png")+".jpg", view); err != nil {
				break
			}
			attached++
		}
	}
	res := map[string]any{"success": true, "model": t.g.Model, "images": entries}
	var notes []string
	if chat {
		res["sent_to_chat"] = true
		notes = append(notes, plural(len(pics), "The picture is", "The pictures are")+
			" already in the chat, sent as an attachment: tell the user it is there, without sending it again.")
	}
	if attached > 0 {
		res["attached"] = true
		if attached == len(pics) {
			notes = append(notes, plural(attached, "A copy is", "Copies are")+" attached to this result for you to look at.")
		} else {
			notes = append(notes, fmt.Sprintf("Copies of the first %d are attached to this result for you to look at.", attached))
		}
	}
	if len(notes) > 0 {
		res["note"] = strings.Join(notes, " ")
	}
	return jsonResult(res)
}

// Picture is one picture Generate made and saved.
type Picture struct {
	Path          string // the saved PNG
	PNG           []byte
	Width, Height int
	Seed          *int64 // the server's seed for it, when it gives one
	Revised       string // the server's revised prompt, when it differs from the prompt
	img           image.Image
}

// ImageRequest is what Generate makes: N (1 to 4) pictures of Prompt, at Size
// (WIDTHxHEIGHT, 256 to 2048 a side). Inputs, when given, are the pictures to
// change (1 to 10, any type an image source may hold), which makes it an
// edit. Size "" is 1024x1024 for a new picture and, for an edit, the last
// input's shape at about that area.
type ImageRequest struct {
	Prompt, Size string
	N            int
	Seed         *int64
	Inputs       [][]byte
}

// Generate makes r's pictures and saves each as a new PNG under
// sessionDir(sub). A blank prompt, a bad size or count, or an input that is
// not a picture fails before any request; a failed request is the server's
// own message; nothing is saved unless every picture decodes.
func (g ImageGen) Generate(ctx context.Context, sub string, r ImageRequest) ([]Picture, error) {
	prompt := strings.TrimSpace(r.Prompt)
	if prompt == "" {
		return nil, errors.New("prompt is required: describe the picture to make")
	}
	size := ""
	if strings.TrimSpace(r.Size) != "" || len(r.Inputs) == 0 {
		var err error
		if size, err = imageSize(r.Size); err != nil {
			return nil, err
		}
	}
	if r.N < 1 || r.N > imageMaxN {
		return nil, fmt.Errorf("n must be 1 to %d; got %d", imageMaxN, r.N)
	}
	if len(r.Inputs) > imageMaxInputs {
		return nil, fmt.Errorf("at most %d pictures can be changed at once; got %d", imageMaxInputs, len(r.Inputs))
	}
	endpoint := "/images/generations"
	body := map[string]any{"model": g.Model, "prompt": prompt, "n": r.N, "output_format": "png"}
	if len(r.Inputs) > 0 {
		endpoint = "/images/edits"
		images := make([]map[string]any, len(r.Inputs))
		for i, data := range r.Inputs {
			url, w, h, err := editInput(data)
			if err != nil {
				return nil, fmt.Errorf("picture %d to change: %v", i+1, err)
			}
			images[i] = map[string]any{"image_url": url}
			if size == "" && i == len(r.Inputs)-1 {
				size = editSize(w, h)
			}
		}
		body["images"] = images
	}
	body["size"] = size
	if r.Seed != nil {
		body["seed"] = *r.Seed
	}
	answer, err := g.request(ctx, endpoint, body)
	if err != nil {
		return nil, err
	}
	made := make([]madeImage, 0, len(answer))
	for i, p := range answer {
		m, err := decodeGenerated(p)
		if err != nil {
			return nil, fmt.Errorf("picture %d of %d: %v", i+1, len(answer), err)
		}
		made = append(made, m)
	}
	dir := g.sessionDir(sub)
	stamp := time.Now().Format("20060102-150405")
	pics := make([]Picture, len(made))
	for i, m := range made {
		path, err := saveNewPNG(dir, stamp+"-"+strconv.Itoa(i+1), m.png)
		if err != nil {
			return nil, errors.New("saving the picture: " + err.Error())
		}
		b := m.img.Bounds()
		pics[i] = Picture{Path: path, PNG: m.png, Width: b.Dx(), Height: b.Dy(), Seed: m.from.Seed, img: m.img}
		if r := strings.TrimSpace(m.from.Revised); r != prompt {
			pics[i].Revised = r
		}
	}
	return pics, nil
}

// sessionDir is where session sub's pictures are saved: Dir/sub, or Dir when
// sub is "" or not a plain name.
func (g ImageGen) sessionDir(sub string) string {
	if sub != "" && !strings.ContainsAny(sub, `/\`) && sub != "." && sub != ".." {
		return filepath.Join(g.Dir, sub)
	}
	return g.Dir
}

// editInput is a picture to change as an edit request carries it: a data URL
// of PNG, JPEG or WebP (what the images API takes) with its long side at most
// imageMaxSide, and its size as sent. Other types become PNG; a larger one is
// scaled down, PNG staying PNG and the rest becoming JPEG.
func editInput(data []byte) (url string, w, h int, err error) {
	mime := SniffImage(data)
	if mime == "" || mime == "image/svg+xml" {
		return "", 0, 0, errors.New("it is not a picture")
	}
	img, err := decodeImage(data, mime)
	if err != nil {
		return "", 0, 0, fmt.Errorf("it could not be read: %v", err)
	}
	b := img.Bounds()
	w, h = b.Dx(), b.Dy()
	keep := mime == "image/png" || mime == "image/jpeg" || mime == "image/webp"
	if long := max(w, h); long > imageMaxSide {
		w, h = max(1, w*imageMaxSide/long), max(1, h*imageMaxSide/long)
		dst := image.NewNRGBA(image.Rect(0, 0, w, h))
		xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, b, xdraw.Src, nil)
		img, keep = dst, false
	}
	switch {
	case keep:
		return dataURL(mime, data), w, h, nil
	case mime == "image/jpeg" || mime == "image/webp":
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, opaque(img), &jpeg.Options{Quality: 90}); err != nil {
			return "", 0, 0, err
		}
		return dataURL("image/jpeg", buf.Bytes()), w, h, nil
	}
	out, err := encodePNG(img)
	if err != nil {
		return "", 0, 0, err
	}
	return dataURL("image/png", out), w, h, nil
}

// editSize is an edit's default size for a last picture of w x h: its shape
// at about imageEditArea pixels, each side a multiple of 32 within
// imageMinSide..imageMaxSide.
func editSize(w, h int) string {
	s := math.Sqrt(float64(imageEditArea) / float64(w*h))
	side := func(v int) int {
		return min(max(int(math.Round(float64(v)*s/32))*32, imageMinSide), imageMaxSide)
	}
	return fmt.Sprintf("%dx%d", side(w), side(h))
}

// picture reads one entry of the tool's images: a plain name is first looked
// up among the pictures this session made; anything else resolves against
// the session's cwd and is read when it is one of the instance's pictures
// (under Dir) or a file the session may read.
func (t generateImageTool) picture(env *Env, ref string) ([]byte, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, errors.New("the entry is empty")
	}
	if !strings.ContainsAny(ref, `/\`) {
		if data, err := readPicture(os.Stat, os.ReadFile, filepath.Join(t.g.sessionDir(env.SessionID), ref)); err == nil {
			return data, nil
		}
	}
	cwd := ""
	if env.State != nil {
		cwd = env.State.Cwd()
	}
	abs, err := env.Policy.Resolve(cwd, ref)
	if err != nil {
		return nil, err
	}
	if inDir(abs, t.g.Dir) {
		return readPicture(os.Stat, os.ReadFile, abs)
	}
	if err := env.Policy.CheckRead(abs); err != nil {
		return nil, err
	}
	return readPicture(func(p string) (os.FileInfo, error) { return envStat(env, p) },
		func(p string) ([]byte, error) { return envReadFile(env, p) }, abs)
}

// readPicture reads the file at path through stat and read, refusing a
// directory, a missing file and one over imgMaxSource.
func readPicture(stat func(string) (os.FileInfo, error), read func(string) ([]byte, error), path string) ([]byte, error) {
	fi, err := stat(path)
	switch {
	case err != nil:
		return nil, errors.New("no such file")
	case fi.IsDir():
		return nil, errors.New("it is a directory")
	case fi.Size() > imgMaxSource:
		return nil, fmt.Errorf("it is over %d MB", imgMaxSource>>20)
	}
	return read(path)
}

// inDir says whether abs is inside dir (or dir with its symlinks resolved).
func inDir(abs, dir string) bool {
	dirs := []string{dir}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dirs = append(dirs, real)
	}
	for _, d := range dirs {
		rel, err := filepath.Rel(d, abs)
		if err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// imageSize is size as the request sends it: "" is 1024x1024, anything but
// WIDTHxHEIGHT with each side 256 to 2048 an error.
func imageSize(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return "1024x1024", nil
	}
	ws, hs, ok := strings.Cut(s, "x")
	w, errW := strconv.Atoi(strings.TrimSpace(ws))
	h, errH := strconv.Atoi(strings.TrimSpace(hs))
	if !ok || errW != nil || errH != nil || w < imageMinSide || h < imageMinSide || w > imageMaxSide || h > imageMaxSide {
		return "", fmt.Errorf("size must be WIDTHxHEIGHT in pixels, %d to %d a side, such as 1024x1024; got %q",
			imageMinSide, imageMaxSide, s)
	}
	return fmt.Sprintf("%dx%d", w, h), nil
}

// request posts body as JSON to endpoint (/images/generations, or
// /images/edits with the pictures as data URLs, the JSON form the edits
// endpoint takes besides multipart, so maitred routes it by model) once: a
// server that is not loaded (maitred's 503 while another llm-mode is up)
// stays so until the admin switches, so a retry would only wait. A failure
// is the server's own message (serverImageError), or what kept the request
// from an answer.
func (g ImageGen) request(ctx context.Context, endpoint string, body map[string]any) ([]generatedImage, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, imageTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(g.BaseURL, "/")+endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if g.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+g.APIKey)
	}
	failed := func(err error) error {
		switch {
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			return fmt.Errorf("the image server did not answer within %d minutes", int(imageTimeout/time.Minute))
		case ctx.Err() != nil:
			return errors.New("cancelled before the pictures came back")
		}
		return fmt.Errorf("the image server could not be reached: %v", unwrapDial(err))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, failed(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, imageBodyMax+1))
	if err != nil {
		return nil, failed(err)
	}
	if resp.StatusCode/100 != 2 {
		return nil, errors.New(serverImageError(resp.StatusCode, data))
	}
	if len(data) > imageBodyMax {
		return nil, fmt.Errorf("the image server's answer is over %d MB", imageBodyMax>>20)
	}
	var out struct {
		Data []generatedImage `json:"data"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("the image server's answer is not the images API's JSON: %v", err)
	}
	if len(out.Data) == 0 {
		return nil, errors.New("the image server sent back no pictures")
	}
	return out.Data, nil
}

// serverImageError is a failed answer in the server's own words, verbatim:
// error.message (OpenAI's shape, and maitred's, whose not-loaded message
// names the llm-mode to ask the admin for), else error as a string, else
// detail as a string; else the status and the start of the body.
func serverImageError(status int, body []byte) string {
	var e struct {
		Error  json.RawMessage `json:"error"`
		Detail json.RawMessage `json:"detail"`
	}
	if json.Unmarshal(body, &e) == nil {
		var obj struct {
			Message string `json:"message"`
		}
		var s, d string
		switch {
		case json.Unmarshal(e.Error, &obj) == nil && strings.TrimSpace(obj.Message) != "":
			return obj.Message
		case json.Unmarshal(e.Error, &s) == nil && strings.TrimSpace(s) != "":
			return s
		case json.Unmarshal(e.Detail, &d) == nil && strings.TrimSpace(d) != "":
			return d
		}
	}
	text := strings.TrimSpace(string(body))
	if len(text) > imageErrorMax {
		cut := imageErrorMax
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		text = text[:cut] + "…"
	}
	if text == "" {
		return fmt.Sprintf("the image server answered HTTP %d", status)
	}
	return fmt.Sprintf("the image server answered HTTP %d: %s", status, text)
}

// decodeGenerated turns an answer's entry into a picture: its b64_json
// decoded, PNG kept as it came and any other image format converted to PNG.
func decodeGenerated(p generatedImage) (madeImage, error) {
	if p.B64 == "" {
		if p.URL != "" {
			return madeImage{}, errors.New("the image server answered with a link instead of the picture")
		}
		return madeImage{}, errors.New("the image server sent back an empty picture")
	}
	raw, err := base64.StdEncoding.DecodeString(p.B64)
	if err != nil {
		return madeImage{}, errors.New("the image server's b64_json is not base64")
	}
	mime := SniffImage(raw)
	if mime == "" || mime == "image/svg+xml" {
		return madeImage{}, errors.New("the image server sent back something that is not a picture")
	}
	img, err := decodeImage(raw, mime)
	if err != nil {
		return madeImage{}, fmt.Errorf("the picture could not be read: %v", err)
	}
	if mime != "image/png" {
		if raw, err = encodePNG(img); err != nil {
			return madeImage{}, err
		}
	}
	return madeImage{png: raw, img: img, from: p}, nil
}

// saveNewPNG writes data to dir/base.png (dir made 0700, the file 0600) and
// returns the path. A name that is taken is never overwritten: base-2.png,
// base-3.png and so on are tried.
func saveNewPNG(dir, base string, data []byte) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	for k := 1; ; k++ {
		name := base + ".png"
		if k > 1 {
			name = base + "-" + strconv.Itoa(k) + ".png"
		}
		path := filepath.Join(dir, name)
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = f.Write(data)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(path)
			return "", err
		}
		return path, nil
	}
}

// viewCopy is the copy of a picture attached for the model: at most
// imageViewSide pixels on its long side, JPEG (quality 85) over white. A
// result's images ride every later request of the session, so the copy is
// small, not the PNG.
func viewCopy(img image.Image) ([]byte, error) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if long := max(w, h); long > imageViewSide {
		nw, nh := max(1, w*imageViewSide/long), max(1, h*imageViewSide/long)
		dst := image.NewNRGBA(image.Rect(0, 0, nw, nh))
		xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, b, xdraw.Src, nil)
		img = dst
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, opaque(img), &jpeg.Options{Quality: 85}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
