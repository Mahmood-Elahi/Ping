package ping

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func (t Target) browserContract() (Target, error) {
	if t.EndpointVariant != "browser_rendered_html_v1" || t.BrowserWaitSelector == "" || t.BrowserIdentityRegex == "" || re("(?i)"+t.BrowserIdentityRegex) == nil || !validSelector(t.BrowserIdentitySelector) {
		return t, errIdentity
	}
	if t.MaxPages > 2 || t.MaxJobs > 20 || t.MaxResponseBytes > 3000000 || t.ProtocolRequestBudget > 2500 || t.BrowserScrollSteps < 0 || t.BrowserScrollSteps > 3 {
		return t, errLimit
	}
	t.EndpointVariant = t.BrowserStaticVariant
	return t, t.staticContract()
}
func (t Target) browserHosts() []string {
	h := append([]string{host(t.ListingURL)}, t.AllowedSourceHosts...)
	return unique(append(h, t.AllowedApplyHosts...)...)
}
func (t Target) checkDocument(final, body string) error {
	u, e := url.Parse(final)
	cfg, err := url.Parse(t.ListingURL)
	if e != nil || err != nil || !allowed(final, t.browserHosts()...) || matches(`/(login|signin|session|captcha|challenge)`, u.Path) {
		return errIdentity
	}
	if host(t.ListingURL) == host(final) && !contains(strings.TrimRight(cfg.Path, "/"), "", "/careers") && contains(strings.TrimRight(u.Path, "/"), "", "/home", "/careers") {
		return errIdentity
	}
	if !matches(`^\s*(?:<!doctype html|<html)`, body) || !matches("</html>", body) || len(body) > t.MaxResponseBytes {
		return errSchema
	}
	doc := document(body)
	for _, n := range selectAll(doc, "script,style,noscript") {
		n.Parent.RemoveChild(n)
	}
	text, title := visible(doc), text(doc, "title")
	if matches(`access denied|request blocked|cloudflare challenge|verify you are human|consent required|session required|session expired|page not found|something went wrong|service unavailable`, text) || matches(`captcha|\b(sign in|log in|login)\b`, title) || len(text) < 5000 && matches("captcha", text) {
		return errBlocked
	}
	ids := selectAll(doc, listingSelector(t.BrowserIdentitySelector))
	if len(ids) == 0 {
		return errIdentity
	}
	for _, n := range ids {
		if !matches(t.BrowserIdentityRegex, clean(content(n))) {
			return errIdentity
		}
	}
	return nil
}

func browserHTML(s *scan) (err error) {
	t, e := s.Target.browserContract()
	if e != nil {
		return e
	}
	if s.browser == nil {
		return errProtocol
	}
	session := nextID()
	var pages, bytes int
	defer func() {
		// Cleanup has its own short deadline. A cancelled transport is already dead.
		if s.ctx.Err() == nil && pages > 0 {
			ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
			defer cancel()
			_, e := s.browser.call(ctx, "release", Object{"session": session}, nil)
			if err == nil && e != nil {
				err = e
			}
		}
	}()
	get := func(raw string) (response, error) {
		var r response
		if pages >= t.MaxPages || bytes >= t.MaxResponseBytes || s.Actions >= s.budget {
			return r, errLimit
		}
		if !allowed(raw, t.browserHosts()...) {
			return r, errIdentity
		}
		ctx, cancel := context.WithTimeout(s.ctx, 35*time.Second)
		defer cancel()
		pages++
		s.PagesRequested++
		a := Object{"session": session, "url": raw, "hosts": t.browserHosts(), "selector": t.BrowserWaitSelector, "timeoutMs": 30000, "maxBytes": t.MaxResponseBytes - bytes, "scrollSteps": t.BrowserScrollSteps, "budget": s.budget - s.Actions}
		f, e := s.browser.call(ctx, "render", a, func() {
			s.Requests++
			s.emit("dispatch", Object{"channel": "browser", "ordinal": s.Requests})
		})
		s.Actions += f.Actions
		s.HTTPStatus = f.Status
		if e != nil {
			return r, e
		}
		if f.Actions != 1+t.BrowserScrollSteps || s.Actions > s.budget || f.Status != 200 || f.Requests == 0 {
			return r, errProtocol
		}
		rawHTML, _ := f.Data["html"].(string)
		final := field(f.Data, "finalURL")
		if e = t.checkDocument(final, rawHTML); e != nil {
			return r, e
		}
		bytes += len(rawHTML)
		if bytes > t.MaxResponseBytes {
			return r, errLimit
		}
		if strings.TrimRight(raw, "/") != strings.TrimRight(final, "/") {
			s.Redirects++
		}
		s.Approved = ptr(true)
		s.OriginalURL = t.ListingURL
		s.FinalURL = final
		s.FinalHost = host(final)
		s.PagesCompleted++
		return response{body: rawHTML, url: final, header: http.Header{"Content-Type": {"text/html"}}, status: 200}, nil
	}
	err = s.staticListings(t, get)
	if err == errLoop {
		return errMutation
	}
	return err
}
