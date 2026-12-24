package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// Images sent from the web remote. The page uploads each one here as it is
// added to the composer; the send then names them, and handleSend pastes each
// file's path into claude's prompt, which claude turns into an attachment.

const (
	remoteImageMaxBytes = 10 << 20
	remoteImageMax      = 5 // per message
	remoteImageKeep     = 7 * 24 * time.Hour
	remoteImageSweep    = 6 * time.Hour
	// remoteImageReadTimeout replaces webReadTimeout for an upload: a phone
	// on a slow link needs longer than a JSON request does.
	remoteImageReadTimeout = 2 * time.Minute
	// remoteImagePolls looks, remoteImagePoll apart, are taken for claude to
	// turn a pasted path into an attachment.
	remoteImagePolls = 50
	remoteImagePoll  = 200 * time.Millisecond
	// remoteImagePollsAll bounds a whole message's images, so the send ends
	// within remoteImageSendTimeout.
	remoteImagePollsAll = 120
	// remoteImageLate is how long after giving up the prompt is looked at
	// again, for an attachment that turns up late.
	remoteImageLate = 2 * time.Second
	// remoteImageSendTimeout is within the page's own (IMAGE_SEND_MS).
	remoteImageSendTimeout = 40 * time.Second
)

// remoteImageExt are the types claude attaches, by sniffed content type.
var remoteImageExt = map[string]string{
	"image/png": "png", "image/jpeg": "jpg", "image/gif": "gif", "image/webp": "webp",
}

// remoteImageID is a stored image's file name, and all the page ever sees or
// sends of it: no path in either direction.
var remoteImageID = regexp.MustCompile(`^[0-9a-f]{32}\.(png|jpg|gif|webp)$`)

// remoteImageDir is ondeck/images beside the voice conductor's state.
func remoteImageDir() (string, error) {
	voice, err := voiceStateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(voice), "images"), nil
}

type remoteImageOK struct {
	ID string `json:"id"`
}

// handleImage stores one uploaded image, private to this user, and answers its
// id. Nothing reaches a session until a send names it.
func (r *webRemote) handleImage(w http.ResponseWriter, req *http.Request) {
	select {
	case r.imageSem <- struct{}{}:
		defer func() { <-r.imageSem }()
	case <-req.Context().Done():
		return
	}
	rc := http.NewResponseController(w)
	by := time.Now().Add(remoteImageReadTimeout)
	// The write deadline runs from the request's headers, so it has to allow
	// for the upload too.
	if err := errors.Join(rc.SetReadDeadline(by), rc.SetWriteDeadline(by.Add(webWriteTimeout))); err != nil && !errors.Is(err, http.ErrNotSupported) {
		teardownLogf("remote: image: deadlines: %v", err)
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, req.Body, remoteImageMaxBytes))
	if err != nil {
		var big *http.MaxBytesError
		if errors.As(err, &big) {
			remoteError(w, http.StatusRequestEntityTooLarge, "image", fmt.Sprintf("that image is over %d MB", remoteImageMaxBytes>>20))
			return
		}
		remoteError(w, http.StatusBadRequest, "image", "the image did not arrive whole; add it again")
		return
	}
	// The bytes decide, not the header or a file name.
	ext, ok := remoteImageExt[http.DetectContentType(data)]
	if !ok {
		remoteError(w, http.StatusUnsupportedMediaType, "image", "only PNG, JPEG, GIF and WebP images can be sent")
		return
	}
	id, err := saveRemoteImage(data, ext)
	if err != nil {
		teardownLogf("remote: image: %v", err)
		remoteError(w, http.StatusInternalServerError, "image", "the lobby could not save the image")
		return
	}
	teardownLogf("remote: stored image %s (%d bytes)", id, len(data))
	remoteJSON(w, remoteImageOK{ID: id})
}

func saveRemoteImage(data []byte, ext string) (string, error) {
	dir, err := remoteImageDir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	id := hex.EncodeToString(b[:]) + "." + ext
	path := filepath.Join(dir, id)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err != nil {
		return "", errors.Join(err, os.Remove(path))
	}
	return id, nil
}

// sweepRemoteImages deletes stored images older than remoteImageKeep. Only
// files named as this code names them are touched.
func sweepRemoteImages(now time.Time) {
	dir, err := remoteImageDir()
	if err != nil {
		return
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			teardownLogf("remote: image sweep: %v", err)
		}
		return
	}
	for _, f := range files {
		info, err := f.Info()
		if err != nil || !info.Mode().IsRegular() || !remoteImageID.MatchString(f.Name()) || now.Sub(info.ModTime()) < remoteImageKeep {
			continue
		}
		if err := os.Remove(filepath.Join(dir, f.Name())); err != nil {
			teardownLogf("remote: image sweep: %v", err)
		}
	}
}

// sweepImages sweeps now and every remoteImageSweep until stop is closed.
func sweepImages(stop <-chan struct{}) {
	tick := time.NewTicker(remoteImageSweep)
	defer tick.Stop()
	for {
		sweepRemoteImages(time.Now())
		select {
		case <-stop:
			return
		case <-tick.C:
		}
	}
}

// remoteImagePaths resolves a send's image ids; "" is no complaint.
func remoteImagePaths(ids []string) (paths []string, complaint string) {
	if len(ids) == 0 {
		return nil, ""
	}
	if len(ids) > remoteImageMax {
		return nil, fmt.Sprintf("at most %d images fit in one message", remoteImageMax)
	}
	dir, err := remoteImageDir()
	if err != nil {
		return nil, "the lobby's image folder can't be found"
	}
	for _, id := range ids {
		if !remoteImageID.MatchString(id) {
			return nil, "unknown image; add it again"
		}
		path := filepath.Join(dir, id)
		if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
			return nil, "an image is no longer stored on this Mac; add it again"
		}
		paths = append(paths, path)
	}
	return paths, ""
}

// attachedImages counts the "[Image #N]" marks in the prompt box of a raw
// capture, which a narrow pane may wrap; ok is false with no box in sight.
func attachedImages(raw string) (n int, ok bool) {
	lines := strings.Split(ansi.Strip(raw), "\n")
	bottom := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if !isRuleLine(lines[i]) {
			continue
		}
		if bottom < 0 {
			bottom = i
			continue
		}
		if !strings.HasPrefix(strings.TrimSpace(lines[i+1]), "❯") {
			return 0, false
		}
		box := strings.Join(strings.Fields(strings.Join(lines[i+1:bottom], "")), "")
		return strings.Count(box, "[Image#"), true
	}
	return 0, false
}

// attachImages pastes each path into pane's empty prompt and waits for claude
// to make an attachment of it. Each goes in a paste of its own: claude keeps a
// path typed, or pasted with anything else, as plain text.
func (r *webRemote) attachImages(pane string, paths []string) error {
	polls := remoteImagePollsAll
	for i, path := range paths {
		if err := r.tmux.pasteText(pane, path); err != nil {
			return err
		}
		done := false
		for p := 0; p < remoteImagePolls && polls > 0 && !done; p++ {
			polls--
			r.sleep(remoteImagePoll)
			raw, err := r.tmux.capture(pane, true, 0)
			if err != nil {
				return err
			}
			n, ok := attachedImages(raw)
			done = ok && n == i+1
		}
		if !done {
			return errNotAttached
		}
	}
	return nil
}

// clearImages takes out what attachImages put in, and reports whether the
// prompt was seen empty after. It looks again after a while: an attachment
// still under way lands in the box just cleared, where a retry would take its
// mark for another image's.
func (r *webRemote) clearImages(pane string) bool {
	empty := false
	for _, wait := range []time.Duration{teardownKeyDelay, remoteImageLate, teardownKeyDelay} {
		if !empty {
			if err := r.tmux.keys(pane, "C-u"); err != nil {
				return false
			}
		}
		r.sleep(wait)
		raw, err := r.tmux.capture(pane, true, 0)
		if err != nil {
			return false
		}
		empty, _ = remotePromptState(raw, r.vimMode)
		if _, ok := attachedImages(raw); !ok {
			return false // no prompt box: C-u means something else here
		}
	}
	return empty
}

var errNotAttached = errors.New("claude did not attach the image")
