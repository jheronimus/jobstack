package server

import (
	"fmt"
	"net/http"
	"strings"
)

func (s *Server) handleSettingsSave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid Form", http.StatusBadRequest)
		return
	}

	updatedCount := 0
	for key, values := range r.PostForm {
		if len(values) > 0 {
			val := strings.TrimSpace(values[0])
			_ = s.st.SetSetting(ctx, key, val)
			updatedCount++
		}
	}

	// Handle checkboxes when unchecked
	if r.PostFormValue("hh_raise_enabled") == "" && strings.Contains(r.URL.RawQuery, "hh") {
		_ = s.st.SetSetting(ctx, "hh_raise_enabled", "false")
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `<div class="status-banner success-banner">Сохранено настроек: %d. Изменения успешно применены.</div>`, updatedCount)
}
