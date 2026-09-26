package dashboardtemplate

import (
	"context"
	"net/http"
	"strconv"
	"time"
)

type controlsViewData struct {
	Mount  string
	Items  []controlViewItem
	Locked bool
}

type controlViewItem struct {
	Mount string
	Meta  persistedControlMeta
	Value ControlValue
}

func (d *dashboard) handleControlAction(w http.ResponseWriter, r *http.Request) {
	if !d.adminRequired(w, r) {
		return
	}
	id := r.PathValue("id")
	ctrl, ok := d.controls[id]
	if !ok {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	var val ControlValue
	switch ctrl.Kind {
	case ControlButton:
		val.String = r.FormValue("value")
	case ControlURLButton:
		val.String = r.FormValue("value")
	case ControlEnum:
		val.String = r.FormValue("value")
	case ControlSliderInt:
		n, _ := strconv.Atoi(r.FormValue("value"))
		val.Int = n
		val.Float = float64(n)
	case ControlSliderFloat:
		f, _ := strconv.ParseFloat(r.FormValue("value"), 64)
		val.Float = f
	default:
		val.String = r.FormValue("value")
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	user_ctx := UserContext{Ctx: ctx, W: &w}
	if err := ctrl.Callback(user_ctx, val); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	Optionslist := ctrl.Options
	if len(ctrl.Options) == 0 && ctrl.OptionsDyn != nil {
		t, err := ctrl.OptionsDyn(ctx)
		Optionslist = t

		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	}

	meta := persistedControlMeta{ID: ctrl.ID, Label: ctrl.Label, Kind: ctrl.Kind, Min: ctrl.Min, Max: ctrl.Max, Step: ctrl.Step, Options: Optionslist}
	item := controlViewItem{Mount: d.mount, Meta: meta, Value: val}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := d.templates.ExecuteTemplate(w, "control_item.html", item); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}
