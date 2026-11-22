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
	// imageViewSide is the long side, at most, of the copy attached for the
	// model to look at.
	imageViewSide = 1024
	imageBodyMax  = 256 << 20
	imageErrorMax = 500
)

func (generateImageTool) Schema() provider.Tool {
	return provider.Tool{Type: "function", Function: provider.ToolFunction{
		Name: "generate_image",
		Description: "Make pictures from a text description. It cannot edit an existing picture: to change one, make a new one " +
			"with a revised prompt. Describe everything the picture should show (subject, setting, style, any text in it). " +
			"Each picture is saved as a PNG. In a chat it arrives there on its own, as an attachment: just tell the user it is there. " +
			"Elsewhere the result gives each file's path. When this session's model takes images, a copy is attached " +
			"to the result for you to look at.",
		Parameters: json.RawMessage(`{
  "type": "object",
  "properties": {
    "prompt": {"type": "string", "description": "What the picture shows, described in full."},
    "size": {"type": "string", "description": "WIDTHxHEIGHT in pixels, 256 to 2048 a side. Default 1024x1024; larger pictures take longer."},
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
		Prompt string `json:"prompt"`
		Size   string `json:"size"`
		N      *int   `json:"n"`
		Seed   *int64 `json:"seed"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return errorResult("invalid arguments: " + err.Error()), nil
	}
	n := 1
	if a.N != nil {
		n = *a.N
	}
	pics, err := t.g.Generate(ctx, env.SessionID, a.Prompt, a.Size, n, a.Seed)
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

// Generate makes n pictures of prompt (size "" for 1024x1024, else
// WIDTHxHEIGHT, 256 to 2048 a side; n 1 to 4) and saves each as a new PNG
// under Dir/sub, or under Dir when sub is "" or not a plain name. A blank
// prompt or a bad size or count fails before any request; a failed request
// is the server's own message; nothing is saved unless every picture decodes.
func (g ImageGen) Generate(ctx context.Context, sub, prompt, size string, n int, seed *int64) ([]Picture, error) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return nil, errors.New("prompt is required: describe the picture to make")
	}
	size, err := imageSize(size)
	if err != nil {
		return nil, err
	}
	if n < 1 || n > imageMaxN {
		return nil, fmt.Errorf("n must be 1 to %d; got %d", imageMaxN, n)
	}
	answer, err := g.request(ctx, prompt, size, n, seed)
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
	dir := g.Dir
	if sub != "" && !strings.ContainsAny(sub, `/\`) && sub != "." && sub != ".." {
		dir = filepath.Join(dir, sub)
	}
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

// request asks the images endpoint for n pictures, once: a server that is
// not loaded (maitred's 503 while another llm-mode is up) stays so until the
// admin switches, so a retry would only wait. A failure is the server's own
// message (serverImageError), or what kept the request from an answer.
func (g ImageGen) request(ctx context.Context, prompt, size string, n int, seed *int64) ([]generatedImage, error) {
	body := map[string]any{"model": g.Model, "prompt": prompt, "size": size, "n": n, "output_format": "png"}
	if seed != nil {
		body["seed"] = *seed
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, imageTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(g.BaseURL, "/")+"/images/generations", bytes.NewReader(payload))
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
