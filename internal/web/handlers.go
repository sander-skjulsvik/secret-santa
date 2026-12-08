package web

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/sander-skjulsvik/secret-santa/internal/draw"
	"github.com/sander-skjulsvik/secret-santa/internal/store"
)

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	if err := s.store.Ping(r.Context()); err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Write([]byte("ok\n"))
}

func (s *Server) home(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, "home", nil)
}

// --- Participants ---

type participantPage struct {
	Name        string
	Title       string
	Description string
	Drawn       bool
	Token       string
	Receiver    string // only on the reveal page
}

// lookup finds the person whose link this is, or answers with a 404.
func (s *Server) lookup(w http.ResponseWriter, r *http.Request) (store.Participant, store.Draw, bool) {
	p, d, err := s.store.ByToken(r.PathValue("token"))
	if errors.Is(err, store.ErrNotFound) {
		s.renderError(w, r, http.StatusNotFound,
			"This link doesn't work. It may have been replaced by a newer one: ask the organiser to send you a new link.")
		return p, d, false
	}
	if err != nil {
		s.serverError(w, r, err)
		return p, d, false
	}
	return p, d, true
}

// participantPage never shows the pick. Chat apps fetch links to build a
// preview, and a preview must not give the name away; they don't press
// buttons.
func (s *Server) participantPage(w http.ResponseWriter, r *http.Request) {
	p, d, ok := s.lookup(w, r)
	if !ok {
		return
	}
	s.render(w, r, http.StatusOK, "participant", participantPage{
		Name: p.Name, Title: d.Title, Description: d.Description, Drawn: d.Drawn(), Token: r.PathValue("token"),
	})
}

func (s *Server) reveal(w http.ResponseWriter, r *http.Request) {
	p, d, ok := s.lookup(w, r)
	if !ok {
		return
	}
	receiver, err := s.store.Reveal(p.ID)
	if errors.Is(err, store.ErrNotDrawn) {
		http.Redirect(w, r, "/p/"+r.PathValue("token"), http.StatusSeeOther)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "reveal", participantPage{
		Name: p.Name, Title: d.Title, Description: d.Description, Drawn: true, Receiver: receiver,
	})
}

// --- Admin ---
//
// The admin pages never show who drew whom: the organiser usually takes part
// too. Nothing in these views holds a pick, and the store has no way to read
// one except Reveal, which only participants' links call.

type adminHomePage struct {
	Draws []store.Draw
	Error string
	Form  struct{ Title, Description string }
}

func (s *Server) adminHome(w http.ResponseWriter, r *http.Request) {
	s.renderAdminHome(w, r, http.StatusOK, adminHomePage{})
}

func (s *Server) renderAdminHome(w http.ResponseWriter, r *http.Request, status int, page adminHomePage) {
	draws, err := s.store.Draws()
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	page.Draws = draws
	s.render(w, r, status, "admin", page)
}

func (s *Server) adminCreateDraw(w http.ResponseWriter, r *http.Request) {
	title, desc := r.PostFormValue("title"), r.PostFormValue("description")
	id, err := s.store.CreateDraw(title, desc)
	var inputErr store.InputError
	if errors.As(err, &inputErr) {
		page := adminHomePage{Error: inputErr.Error()}
		page.Form.Title, page.Form.Description = title, desc
		s.renderAdminHome(w, r, http.StatusBadRequest, page)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/admin/draws/%d", id), http.StatusSeeOther)
}

type adminParticipant struct {
	store.Participant
	PartnerName    string
	PartnerChoices []store.Participant
}

type adminDrawPage struct {
	Draw         store.Draw
	Participants []adminParticipant
	Seen         int
	WithoutLink  int
	CanDraw      bool
	MinPeople    int
	Error        string
	NewName      string
}

func (s *Server) renderAdminDraw(w http.ResponseWriter, r *http.Request, status int, drawID int64, errMsg, newName string) {
	d, err := s.store.Draw(drawID)
	if errors.Is(err, store.ErrNotFound) {
		s.renderError(w, r, http.StatusNotFound, "That draw doesn't exist.")
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	people, err := s.store.Participants(drawID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	names := map[int64]string{}
	for _, p := range people {
		names[p.ID] = p.Name
	}
	page := adminDrawPage{Draw: d, Error: errMsg, NewName: newName, MinPeople: draw.MinParticipants}
	for _, p := range people {
		ap := adminParticipant{Participant: p, PartnerName: names[p.PartnerID]}
		for _, other := range people {
			// Offer only people without a partner, so a choice never breaks
			// up another couple by surprise.
			if other.ID != p.ID && (other.PartnerID == 0 || other.PartnerID == p.ID) {
				ap.PartnerChoices = append(ap.PartnerChoices, other)
			}
		}
		page.Participants = append(page.Participants, ap)
		if p.Seen() {
			page.Seen++
		}
		if !p.HasLink {
			page.WithoutLink++
		}
	}
	page.CanDraw = !d.Drawn() && len(people) >= page.MinPeople
	s.render(w, r, status, "admin_draw", page)
}

func (s *Server) adminDraw(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(w, r, "id")
	if !ok {
		return
	}
	s.renderAdminDraw(w, r, http.StatusOK, id, "", "")
}

// afterChange redirects back to the draw on success, and shows the draw
// page with the problem otherwise.
func (s *Server) afterChange(w http.ResponseWriter, r *http.Request, drawID int64, err error, newName string) {
	var inputErr store.InputError
	switch {
	case err == nil:
		http.Redirect(w, r, fmt.Sprintf("/admin/draws/%d", drawID), http.StatusSeeOther)
	case errors.As(err, &inputErr):
		s.renderAdminDraw(w, r, http.StatusBadRequest, drawID, inputErr.Error(), newName)
	case errors.Is(err, store.ErrDrawn), errors.Is(err, store.ErrNotDrawn):
		s.renderAdminDraw(w, r, http.StatusConflict, drawID, capitalise(err.Error())+".", newName)
	case errors.Is(err, store.ErrNotFound):
		s.renderError(w, r, http.StatusNotFound, "That draw or person doesn't exist.")
	default:
		s.serverError(w, r, err)
	}
}

func capitalise(s string) string {
	if s == "" || s[0] < 'a' || s[0] > 'z' {
		return s
	}
	return string(s[0]-'a'+'A') + s[1:]
}

func (s *Server) adminUpdateDraw(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(w, r, "id")
	if !ok {
		return
	}
	err := s.store.UpdateDraw(id, r.PostFormValue("title"), r.PostFormValue("description"))
	s.afterChange(w, r, id, err, "")
}

func (s *Server) adminDeleteDraw(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(w, r, "id")
	if !ok {
		return
	}
	if !confirmed(r) {
		s.renderAdminDraw(w, r, http.StatusBadRequest, id, "Tick the box to confirm deleting the draw.", "")
		return
	}
	if err := s.store.DeleteDraw(id); err != nil {
		s.afterChange(w, r, id, err, "")
		return
	}
	http.Redirect(w, r, "/admin", http.StatusSeeOther)
}

func (s *Server) adminAddParticipant(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(w, r, "id")
	if !ok {
		return
	}
	name := r.PostFormValue("name")
	_, err := s.store.AddParticipant(id, name)
	s.afterChange(w, r, id, err, name)
}

func (s *Server) adminRemoveParticipant(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(w, r, "id")
	if !ok {
		return
	}
	pid, ok := s.pathID(w, r, "pid")
	if !ok {
		return
	}
	s.afterChange(w, r, id, s.store.RemoveParticipant(id, pid), "")
}

func (s *Server) adminSetPartner(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(w, r, "id")
	if !ok {
		return
	}
	pid, ok := s.pathID(w, r, "pid")
	if !ok {
		return
	}
	partner, err := strconv.ParseInt(r.PostFormValue("partner"), 10, 64)
	if err != nil || partner < 0 {
		s.renderAdminDraw(w, r, http.StatusBadRequest, id, "Pick a partner from the list.", "")
		return
	}
	if err := s.store.SetPartner(id, pid, partner); err != nil {
		s.afterChange(w, r, id, err, "")
		return
	}
	// Back to the same row, so saving doesn't jump to the top of a long list.
	http.Redirect(w, r, fmt.Sprintf("/admin/draws/%d#p%d", id, pid), http.StatusSeeOther)
}

type link struct {
	Name string
	URL  string
}

type adminLinksPage struct {
	Draw     store.Draw
	Links    []link
	Replaced bool
}

func (s *Server) linkURL(token string) string { return s.base + "/p/" + token }

func (s *Server) adminMakeLinks(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(w, r, "id")
	if !ok {
		return
	}
	made, err := s.store.MakeMissingLinks(id)
	if err != nil {
		s.afterChange(w, r, id, err, "")
		return
	}
	s.renderLinks(w, r, id, made, false)
}

func (s *Server) adminReplaceLink(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(w, r, "id")
	if !ok {
		return
	}
	pid, ok := s.pathID(w, r, "pid")
	if !ok {
		return
	}
	if !confirmed(r) {
		s.renderAdminDraw(w, r, http.StatusBadRequest, id, "Tick the box to confirm replacing the link.", "")
		return
	}
	made, err := s.store.ReplaceLink(id, pid)
	if err != nil {
		s.afterChange(w, r, id, err, "")
		return
	}
	s.renderLinks(w, r, id, []store.NewLink{made}, true)
}

func (s *Server) renderLinks(w http.ResponseWriter, r *http.Request, drawID int64, made []store.NewLink, replaced bool) {
	d, err := s.store.Draw(drawID)
	if err != nil {
		s.afterChange(w, r, drawID, err, "")
		return
	}
	page := adminLinksPage{Draw: d, Replaced: replaced}
	for _, m := range made {
		page.Links = append(page.Links, link{Name: m.Name, URL: s.linkURL(m.Token)})
	}
	s.render(w, r, http.StatusOK, "admin_links", page)
}

func (s *Server) adminRunDraw(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(w, r, "id")
	if !ok {
		return
	}
	s.afterChange(w, r, id, s.store.RunDraw(id, s.cfg.Rand()), "")
}

func (s *Server) adminUndoDraw(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(w, r, "id")
	if !ok {
		return
	}
	if !confirmed(r) {
		s.renderAdminDraw(w, r, http.StatusBadRequest, id, "Tick the box to confirm undoing the draw.", "")
		return
	}
	s.afterChange(w, r, id, s.store.UndoDraw(id), "")
}

// confirmed reports whether the form's confirmation box was ticked. The site
// has no JavaScript, so this stands in for a confirmation dialog.
func confirmed(r *http.Request) bool { return r.PostFormValue("confirm") == "yes" }

func (s *Server) pathID(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id <= 0 {
		s.renderError(w, r, http.StatusNotFound, "That page doesn't exist.")
		return 0, false
	}
	return id, true
}

func (s *Server) serverError(w http.ResponseWriter, r *http.Request, err error) {
	s.log.Error("request failed", "route", r.Pattern, "err", err)
	s.renderError(w, r, http.StatusInternalServerError, "Something went wrong.")
}
