package web

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	langregistry "github.com/egekocabas/munichbrief/internal/languages"
	"github.com/egekocabas/munichbrief/internal/munichmap"
	"github.com/egekocabas/munichbrief/internal/store"
)

func (s *Server) scope(request *http.Request) store.PresentationScope {
	language, _ := s.routeLanguage(request)
	if language == "" {
		language = s.preferredLanguage(request)
	}
	return store.PresentationScope{
		Language: language, TranslationLanguage: language,
		PublicOnly: s.options.PresentationMode == "public" || s.isPublicRequest(request),
	}
}

func (s *Server) redirectRoot(response http.ResponseWriter, request *http.Request) {
	if request.URL.Path != "/" {
		http.NotFound(response, request)
		return
	}
	language := s.preferredLanguage(request)
	target := &url.URL{Path: "/" + language, RawQuery: request.URL.RawQuery}
	canonicalTarget := "/" + language
	if page, err := requestedPage(request); err == nil {
		canonicalTarget = timelineURL(language, page)
	}
	if request.URL.RawQuery == "" && s.scope(request).PublicOnly {
		preferred, _ := url.Parse(s.readerHomeURL(request, language))
		target = preferred
		canonicalTarget = target.RequestURI()
	}
	response.Header().Set("Cache-Control", "private, no-store")
	s.prepareRedirectDiscovery(response, request, canonicalTarget)
	http.Redirect(response, request, target.RequestURI(), http.StatusFound)
}

func (s *Server) redirectLegacyAbout(response http.ResponseWriter, request *http.Request) {
	language := s.preferredLanguage(request)
	target := &url.URL{Path: "/" + language + "/about", RawQuery: request.URL.RawQuery}
	s.prepareRedirectDiscovery(response, request, "/"+language+"/about")
	http.Redirect(response, request, target.RequestURI(), http.StatusFound)
}

func (s *Server) redirectLegacyIncident(response http.ResponseWriter, request *http.Request) {
	id, err := strconv.ParseInt(request.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		http.NotFound(response, request)
		return
	}
	language := s.preferredLanguage(request)
	canonicalTarget := fmt.Sprintf("/%s/incidents/%d", language, id)
	target := &url.URL{Path: canonicalTarget, RawQuery: request.URL.RawQuery}
	s.prepareRedirectDiscovery(response, request, canonicalTarget)
	http.Redirect(response, request, target.RequestURI(), http.StatusFound)
}

func (s *Server) base(request *http.Request, language, canonicalRelativeURL string) basePage {
	canonicalOrigin := s.canonicalOrigin(request)
	languageDefinition, _ := s.languageByCode(language)
	page := basePage{
		Lang: language, LanguageTag: languageDefinition.Tag.String(), CanonicalLanguageCode: s.canonicalLanguage().Code, HomeURL: s.readerHomeURL(request, language), AboutURL: "/" + language + "/about",
		CurrentURL:      request.URL.RequestURI(),
		Description:     s.localization.Text(language, "SiteDescription"),
		CanonicalOrigin: canonicalOrigin, CanonicalURL: canonicalOrigin + canonicalRelativeURL,
		OpenGraphLocale: languageDefinition.OpenGraphLocale,
		SocialTitle:     "MunichBrief", SocialType: "website",
		SocialImageURL: canonicalOrigin + "/social/" + language + "/home?v=" + s.socialCards.version,
		SocialImageAlt: s.localization.Text(language, "SocialImageAlt"),
		Fixture:        s.options.SourceMode == "fixture", Review: s.options.PresentationMode == "review" && !s.isPublicRequest(request),
	}
	page.setAIMetadata("false", nil)
	page.ShowAIDisclosure = !aiDisclosureAcknowledged(request)
	page.ShowReviewNotice = page.Review
	if page.Review && request.URL.Query().Get("show-ai-disclosure") == "1" {
		page.ShowAIDisclosure = true
	}
	if s.options.Build.Commit != "" {
		page.BuildCommit = s.options.Build.Commit
		if s.options.Build.Commit != "dev" {
			page.BuildCommit = s.options.Build.Commit[:7]
			page.BuildCommitURL = "https://github.com/egekocabas/munichbrief/commit/" + s.options.Build.Commit
		}
		page.BuildTime = s.options.Build.BuiltAt.Format(time.RFC3339)
		page.BuildTimeLabel = s.options.Build.BuiltAt.In(s.location).Format("02.01.2006, 15:04") + " CET"
	}
	page.Robots = "index,follow,max-image-preview:large"
	if page.Review {
		page.Robots = "noindex,nofollow,noarchive"
	}
	if strings.HasPrefix(page.SocialImageURL, "https://") {
		page.SocialImageSecureURL = page.SocialImageURL
	}
	page.RegisteredLanguageTags = make([]string, 0, len(s.languages))
	for _, definition := range s.languages {
		page.RegisteredLanguageTags = append(page.RegisteredLanguageTags, definition.Tag.String())
		relativeURL := localizedRelativeURL(canonicalRelativeURL, language, definition.Code)
		page.LanguageAlternates = append(page.LanguageAlternates, languageLink{Code: definition.Code, Tag: definition.Tag.String(), URL: canonicalOrigin + relativeURL})
		if definition.Code != language {
			page.OpenGraphLocaleAlternates = append(page.OpenGraphLocaleAlternates, definition.OpenGraphLocale)
		}
		if definition.Code != language {
			page.LanguageSwitches = append(page.LanguageSwitches, languageLink{
				Code: definition.Code, Tag: definition.Tag.String(), URL: alternateLanguageURL(request.URL, language, definition.Code),
				Label: s.localization.Text(language, definition.SwitchMessageID), DisplayName: definition.DisplayName,
			})
		}
	}
	fallback := s.canonicalLanguage()
	fallbackURL := localizedRelativeURL(canonicalRelativeURL, language, fallback.Code)
	page.LanguageAlternates = append(page.LanguageAlternates, languageLink{Code: "x-default", Tag: "x-default", URL: canonicalOrigin + fallbackURL})
	page.StructuredData = structuredPageData(page, "CollectionPage")
	return page
}

func (s *Server) prepareHTML(response http.ResponseWriter, request *http.Request, page basePage) {
	response.Header().Set("Content-Type", "text/html; charset=utf-8")
	response.Header().Set("Content-Language", page.LanguageTag)
	addVary(response.Header(), "Cookie", "Accept-Language")
	response.Header().Set("Cache-Control", "private, no-store")
	response.Header().Set("X-Content-Type-Options", "nosniff")
	setAIResponseHeaders(response.Header(), page)
	s.setDocumentLinks(response.Header(), page)
	if s.scope(request).PublicOnly {
		response.Header().Set("Content-Signal", contentSignal)
		addVary(response.Header(), "Accept")
	}
	if strings.HasPrefix(page.Robots, "noindex") {
		response.Header().Set("X-Robots-Tag", page.Robots)
	}
}

func (s *Server) timeline(response http.ResponseWriter, request *http.Request) {
	language, ok := s.routeLanguage(request)
	if !ok {
		http.NotFound(response, request)
		return
	}
	s.setLanguagePreference(response, language)
	filters, explicit, err := readerURLFilters(request)
	if err != nil {
		status := http.StatusBadRequest
		if len(request.URL.RawQuery) > maxReaderQueryBytes {
			status = http.StatusRequestURITooLong
		}
		http.Error(response, s.localization.Text(language, "SearchInvalid"), status)
		return
	}
	page, err := requestedPage(request)
	if err != nil {
		http.Error(response, "invalid page", http.StatusBadRequest)
		return
	}
	scope := s.scope(request)
	view, size, err := readerOptions(request, s.options.PageSize)
	if err != nil {
		http.Error(response, s.localization.Text(language, "SearchInvalid"), http.StatusBadRequest)
		return
	}
	if !explicit {
		filters = readSearch(request)
	}
	search := filters.Active()
	if scope.PublicOnly && !explicit && search {
		response.Header().Set("Cache-Control", "private, no-store")
		addVary(response.Header(), "Cookie")
		http.Redirect(response, request, listingURL(language, filters, view, size, 1), http.StatusFound)
		return
	}
	var incidents []store.IncidentRecord
	var total int
	if scope.PublicOnly {
		var result store.ReaderResult
		result, err = s.store.ListReaderEntries(request.Context(), store.ReaderQuery{Language: language, SourceMode: s.options.SourceMode, View: view, Limit: size, Offset: (page - 1) * size, Filters: filters})
		incidents, total = result.Records, result.Total
	} else {
		incidents, total, err = s.store.ListPresentationEntries(request.Context(), size, (page-1)*size, s.options.SourceMode, scope)
	}
	if err != nil {
		s.internalError(response, request, "list incidents", err)
		return
	}
	totalPages := max(1, (total+size-1)/size)
	if page > totalPages {
		http.NotFound(response, request)
		return
	}
	listURL := listingURL(language, filters, view, size, page)
	if scope.PublicOnly {
		if explicit && readerFilterValues(filters).Encode() != readerFilterValues(readSearch(request)).Encode() {
			if err := s.writeSearch(response, filters); err != nil {
				http.Error(response, s.localization.Text(language, "SearchInvalid"), http.StatusBadRequest)
				return
			}
		}
		s.writeTimelineView(response, view)
		if explicit && request.URL.RequestURI() != listURL {
			response.Header().Set("Cache-Control", "private, no-store")
			addVary(response.Header(), "Cookie")
			http.Redirect(response, request, listURL, http.StatusFound)
			return
		}
	}
	base := s.base(request, language, listURL)
	if search || view != "published" || size != 20 {
		base.Robots = "noindex,follow"
		base.LanguageAlternates = nil
	}
	base.setAIMetadata(aiGeneratedState(incidents), nil)
	base.StructuredData = structuredPageData(base, "CollectionPage")
	if page > 1 {
		base.PreviousCanonicalURL = base.CanonicalOrigin + listingURL(language, filters, view, size, page-1)
	}
	if page < totalPages {
		base.NextCanonicalURL = base.CanonicalOrigin + listingURL(language, filters, view, size, page+1)
	}
	data := timelinePage{
		basePage: base, Groups: s.groupByDay(incidents, base.Lang), Page: page, TotalPages: totalPages, Total: total,
		Shown:    len(incidents),
		Previous: page - 1, Next: page + 1, HasPrevious: page > 1, HasNext: page < totalPages,
	}
	s.decorateReader(&data, language, search, view, size, filters)
	if scope.PublicOnly && view == "incident" {
		data.Groups = s.groupByIncident(incidents, language)
	}
	data.Areas, err = s.store.ReaderAreas(request.Context(), language, s.options.SourceMode)
	if err != nil {
		s.internalError(response, request, "list reader areas", err)
		return
	}
	s.decorateNeighborhoods(&data, request)
	if scope.PublicOnly && wantsMarkdown(request.Header.Get("Accept")) {
		s.prepareMarkdown(response, base)
		s.renderTimelineMarkdown(response, data)
		return
	}
	s.prepareHTML(response, request, base)
	if err := s.timelineTemplate.ExecuteTemplate(response, "layout", data); err != nil {
		s.logger.ErrorContext(request.Context(), "render timeline", "error", err)
	}
}

func (s *Server) detail(response http.ResponseWriter, request *http.Request) {
	language, ok := s.routeLanguage(request)
	if !ok {
		http.NotFound(response, request)
		return
	}
	s.setLanguagePreference(response, language)
	id, err := strconv.ParseInt(request.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		http.NotFound(response, request)
		return
	}
	page, err := requestedPage(request)
	if err != nil {
		http.Error(response, "invalid page", http.StatusBadRequest)
		return
	}
	scope := s.scope(request)
	incident, err := s.store.GetPresentationIncident(request.Context(), id, scope)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(response, request)
		return
	}
	if err != nil {
		s.internalError(response, request, "get incident", err)
		return
	}
	if (s.options.SourceMode == "fixture" && incident.FetchStatus != "fixture") || (s.options.SourceMode == "live" && incident.FetchStatus == "fixture") {
		http.NotFound(response, request)
		return
	}
	canonicalRelativeURL := fmt.Sprintf("/%s/incidents/%d", language, id)
	base := s.base(request, language, canonicalRelativeURL)
	for _, definition := range s.translatedLanguages() {
		if definition.Code == language {
			continue
		}
		translatedScope := scope
		translatedScope.Language = definition.Code
		translatedScope.PublicOnly = true
		if _, translatedErr := s.store.GetPresentationIncident(request.Context(), id, translatedScope); errors.Is(translatedErr, store.ErrNotFound) {
			base.removeLanguage(definition)
		} else if translatedErr != nil {
			s.internalError(response, request, "check incident translation", translatedErr)
			return
		}
	}
	view := s.incidentForLanguage(incident, base.Lang)
	base.Description = excerpt(view.Summary, 160)
	if base.Description == "" {
		base.Description = s.localization.Text(language, "SiteDescription")
	}
	base.SocialTitle = view.Title + " · MunichBrief"
	base.SocialType = "article"
	base.SocialImageURL = fmt.Sprintf("%s/social/%s/incidents/%d?v=%s", base.CanonicalOrigin, language, id, s.socialCards.version)
	if strings.HasPrefix(base.SocialImageURL, "https://") {
		base.SocialImageSecureURL = base.SocialImageURL
	}
	base.SocialImageAlt = base.SocialTitle
	if view.Record.HasAI {
		base.SocialImageAlt = s.localization.Text(language, "AIGeneratedContent") + ": " + base.SocialTitle
	}
	if view.Record.HasAI {
		base.setAIMetadata("true", &view.Record)
	}
	base.PublishedTime = view.Record.PublishedAt.Format(time.RFC3339)
	modifiedAt := view.Record.UpdatedAt
	if view.Record.AIGeneratedAt != nil && view.Record.AIGeneratedAt.After(modifiedAt) {
		modifiedAt = *view.Record.AIGeneratedAt
	}
	if view.Record.AIPublicAssistanceVerificationGeneratedAt != nil && view.Record.AIPublicAssistanceVerificationGeneratedAt.After(modifiedAt) {
		modifiedAt = *view.Record.AIPublicAssistanceVerificationGeneratedAt
	}
	if view.Record.AICategoryVerificationGeneratedAt != nil && view.Record.AICategoryVerificationGeneratedAt.After(modifiedAt) {
		modifiedAt = *view.Record.AICategoryVerificationGeneratedAt
	}
	if view.Record.AILocationVerificationGeneratedAt != nil && view.Record.AILocationVerificationGeneratedAt.After(modifiedAt) {
		modifiedAt = *view.Record.AILocationVerificationGeneratedAt
	}
	if view.Translated && view.Record.AITranslationGeneratedAt != nil && view.Record.AITranslationGeneratedAt.After(modifiedAt) {
		modifiedAt = *view.Record.AITranslationGeneratedAt
	}
	base.ModifiedTime = modifiedAt.Format(time.RFC3339)
	base.StructuredData = structuredArticleData(base, view)
	data := detailPage{basePage: base, Incident: view, BackURL: listingURL(base.Lang, readSearch(request), readTimelineView(request), s.options.PageSize, page), ShowOriginalSection: base.Review && view.Record.HasAI}
	if scope.PublicOnly {
		data.CorrectionURL = fmt.Sprintf("/%s/contact?incident=%d#contact-form", language, id)
		filters := readSearch(request)
		filters.Area, filters.Areas, filters.District = view.AreaName, nil, ""
		data.Incident.AreaURL = readerActionURL(language, filters, readTimelineView(request), s.options.PageSize)
		filters = readSearch(request)
		filters.Category = view.Record.AICategory
		data.Incident.CategoryURL = readerActionURL(language, filters, readTimelineView(request), s.options.PageSize)
	}
	if scope.PublicOnly && wantsMarkdown(request.Header.Get("Accept")) {
		s.prepareMarkdown(response, base)
		s.renderDetailMarkdown(response, data)
		return
	}
	s.prepareHTML(response, request, base)
	if err := s.detailTemplate.ExecuteTemplate(response, "layout", data); err != nil {
		s.logger.ErrorContext(request.Context(), "render incident detail", "incident_id", id, "error", err)
	}
}

func (s *Server) about(response http.ResponseWriter, request *http.Request) {
	language, ok := s.routeLanguage(request)
	if !ok {
		http.NotFound(response, request)
		return
	}
	s.setLanguagePreference(response, language)
	base := s.base(request, language, "/"+language+"/about")
	base.ShowAIDisclosure = false
	base.ShowReviewNotice = false
	base.Description = s.localization.Text(language, "AboutIntro")
	base.SocialTitle = s.localization.Text(language, "About") + " · MunichBrief"
	base.SocialImageURL = base.CanonicalOrigin + "/social/" + language + "/about?v=" + s.socialCards.version
	if strings.HasPrefix(base.SocialImageURL, "https://") {
		base.SocialImageSecureURL = base.SocialImageURL
	}
	base.DocumentModifiedDate = informationPageUpdatedAt("about").Format(time.DateOnly)
	base.StructuredData = structuredPageData(base, "AboutPage")
	data := aboutPage{
		basePage:     base,
		UpdatedLabel: s.formatIncidentDate(language, informationPageUpdatedAt("about")),
		StreetURL:    "https://opendata.muenchen.de/dataset/erlaeuterung_strassennamen",
		DistrictURL:  munichmap.SourceURL,
		LicenseURL:   munichmap.LicenseURL,
		Attribution:  munichmap.Attribution,
	}
	if s.scope(request).PublicOnly && wantsMarkdown(request.Header.Get("Accept")) {
		s.prepareMarkdown(response, base)
		s.renderAboutMarkdown(response, data)
		return
	}
	s.prepareHTML(response, request, base)
	if err := s.aboutTemplate.ExecuteTemplate(response, "layout", data); err != nil {
		s.logger.ErrorContext(request.Context(), "render about page", "error", err)
	}
}

func (s *Server) setLanguagePreference(response http.ResponseWriter, language string) {
	http.SetCookie(response, &http.Cookie{
		Name: "munichbrief_language", Value: language, Path: "/", MaxAge: 365 * 24 * 60 * 60,
		Expires: time.Now().Add(365 * 24 * time.Hour), HttpOnly: true,
		Secure: s.options.SecureCookies, SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) incidentForLanguage(record store.IncidentRecord, language string) (view incidentView) {
	defer func() { view.Title = readerTitle(view.Title, record.Number) }()
	languageDefinition, registered := s.languageByCode(language)
	if !registered {
		languageDefinition = s.canonicalLanguage()
	}
	state := record.ProcessingState()
	view = incidentView{
		Record: record, ContentLanguage: s.canonicalLanguage().Tag.String(),
		ProcessingState: strings.ReplaceAll(state, "_", "-"), ProcessingLabel: s.processingLabel(state, language),
	}
	if record.HasAI {
		view.CategoryLabel = s.metadataCodeLabel(language, "Category", record.AICategory)
		view.AreaName = record.AIAreaName
		view.ReportKindLabel = s.metadataCodeLabel(language, "ReportKind", record.AIReportKind)
		view.EventLabel = s.localization.Text(language, "TimeStatedInReport")
		view.EventText = s.formatIncidentTime(record, language)
		if record.AIPublicAssistanceStatus == "requested" {
			view.PublicAssistance = true
			view.PublicAssistanceLabel = s.localization.Text(language, "PublicAssistanceRequested")
			var assistanceTypes []string
			if json.Unmarshal([]byte(record.AIPublicAssistanceTypes), &assistanceTypes) == nil {
				for _, code := range assistanceTypes {
					if label := s.metadataCodeLabel(language, "AssistanceType", code); label != "" {
						view.PublicAssistanceTypes = append(view.PublicAssistanceTypes, label)
					}
				}
			}
			view.PublicAssistanceTypesText = strings.Join(view.PublicAssistanceTypes, ", ")
		}
		if !languageDefinition.Canonical && (record.AITranslatedTitle == "" || record.AITranslatedSummary == "") {
			view.Record.HasAI = false
			view.Title, view.Summary = record.TitleDE, excerpt(record.BodyDE, 190)
			view.ShowOriginalMessage = record.HasIncident
			return view
		}
		view.ContentLanguage = languageDefinition.Tag.String()
		if !languageDefinition.Canonical {
			view.Translated = true
			view.Title, view.Summary = record.AITranslatedTitle, record.AITranslatedSummary
		} else {
			view.Title, view.Summary = record.AITitleDE, record.AISummaryDE
		}
		view.ProcessingSystem = s.localization.Text(language, "MetadataFirstPipeline")
		view.ProcessingSteps = []processingStepView{
			{Number: 1, Name: s.localization.Text(language, "IncidentMetadataStep"), Model: record.AIMetadataModel, PromptVersion: record.AIMetadataPromptVersion, GeneratedAt: record.AIMetadataGeneratedAt},
			{Number: 2, Name: s.localization.Text(language, "GermanPresentationStep"), Model: record.AIModel, PromptVersion: record.AIPromptVersion, GeneratedAt: record.AIGeneratedAt},
		}
		if record.AIPublicAssistanceVerificationModel != "" {
			view.ProcessingSteps = append(view.ProcessingSteps, processingStepView{
				Label: s.localization.Text(language, "PublicAssistanceVerificationStep"), Name: s.localization.Text(language, "PublicAssistanceVerificationStep"), Model: record.AIPublicAssistanceVerificationModel,
				PromptVersion: record.AIPublicAssistanceVerificationPromptVersion, GeneratedAt: record.AIPublicAssistanceVerificationGeneratedAt,
			})
		}
		if record.AICategoryVerificationModel != "" {
			view.ProcessingSteps = append(view.ProcessingSteps, processingStepView{
				Label: s.localization.Text(language, "CategoryVerificationStep"), Name: s.localization.Text(language, "CategoryVerificationStep"), Model: record.AICategoryVerificationModel,
				PromptVersion: record.AICategoryVerificationPromptVersion, GeneratedAt: record.AICategoryVerificationGeneratedAt,
			})
		}
		if record.AILocationVerificationModel != "" {
			view.ProcessingSteps = append(view.ProcessingSteps, processingStepView{
				Label: s.localization.Text(language, "LocationVerificationStep"), Name: s.localization.Text(language, "LocationVerificationStep"), Model: record.AILocationVerificationModel,
				PromptVersion: record.AILocationVerificationPromptVersion, GeneratedAt: record.AILocationVerificationGeneratedAt,
			})
		}
		if !languageDefinition.Canonical {
			view.ProcessingSteps = append(view.ProcessingSteps, processingStepView{
				Label: s.localization.Text(language, "Translation"), Name: s.localization.Text(language, languageDefinition.StepMessageID),
				Model: record.AITranslationModel, PromptVersion: record.AITranslationPromptVersion, GeneratedAt: record.AITranslationGeneratedAt,
			})
		}
		return view
	}
	view.Title, view.Summary = record.TitleDE, excerpt(record.BodyDE, 190)
	view.ShowOriginalMessage = record.HasIncident
	return view
}

func (s *Server) metadataCodeLabel(language, group, code string) string {
	if code == "" || code == "unknown" || code == "unclear" || code == "not_requested" {
		return ""
	}
	keys := map[string]map[string]string{
		"Category":       {"traffic": "CategoryTraffic", "theft_burglary": "CategoryTheftBurglary", "robbery_extortion": "CategoryRobberyExtortion", "violence": "CategoryViolence", "sexual_offense": "CategorySexualOffense", "fraud_cyber": "CategoryFraudCyber", "drugs": "CategoryDrugs", "fire_hazard": "CategoryFireHazard", "property_damage": "CategoryPropertyDamage", "missing_wanted": "CategoryMissingWanted", "police_operation": "CategoryPoliceOperation", "other": "CategoryOther"},
		"ReportKind":     {"incident": "ReportKindIncident", "follow_up": "ReportKindFollowUp", "missing_person": "ReportKindMissingPerson", "wanted_person": "ReportKindWantedPerson", "public_warning": "ReportKindPublicWarning", "other": "ReportKindOther"},
		"AssistanceType": {"witness_observations": "AssistanceWitnessObservations", "identify_person": "AssistanceIdentifyPerson", "locate_person": "AssistanceLocatePerson", "photo_video_material": "AssistancePhotoVideo", "vehicle_information": "AssistanceVehicleInformation", "property_information": "AssistancePropertyInformation", "other_information": "AssistanceOtherInformation"},
		"DayPart":        {"morning": "DayPartMorning", "midday": "DayPartMidday", "afternoon": "DayPartAfternoon", "evening": "DayPartEvening", "night": "DayPartNight"},
	}
	key := keys[group][code]
	if key == "" {
		return ""
	}
	return s.localization.Text(language, key)
}

func (s *Server) formatIncidentTime(record store.IncidentRecord, language string) string {
	if record.AIEventStartDate == "" {
		return ""
	}
	startDate, err := time.ParseInLocation("2006-01-02", record.AIEventStartDate, s.location)
	if err != nil {
		return ""
	}
	dateText := s.formatIncidentDate(language, startDate)
	start := dateText
	if part := s.metadataCodeLabel(language, "DayPart", record.AIEventDayPart); part != "" {
		start += ", " + part
	} else if record.AIEventStartTime != "" {
		start += ", " + record.AIEventStartTime
	}
	return start
}

func (s *Server) formatIncidentDate(language string, value time.Time) string {
	if definition, ok := s.languageByCode(language); ok {
		return definition.FormatDate(value)
	}
	return s.canonicalLanguage().FormatDate(value)
}

func (s *Server) processingLabel(state, language string) string {
	switch state {
	case "ready":
		return s.localization.Text(language, "AISummary")
	case "queued":
		return s.localization.Text(language, "Queued")
	case "running":
		return s.localization.Text(language, "Running")
	case "retrying":
		return s.localization.Text(language, "Retrying")
	case "needs_review":
		return s.localization.Text(language, "NeedsReview")
	case "failed":
		return s.localization.Text(language, "NeedsReview")
	default:
		return s.localization.Text(language, "NotProcessed")
	}
}

func (s *Server) groupByDay(incidents []store.IncidentRecord, language string) []dayGroup {
	groups := make([]dayGroup, 0)
	var currentDate string
	for _, incident := range incidents {
		localTime := incident.PublishedAt.In(s.location)
		date := localTime.Format("2006-01-02")
		if date != currentDate {
			groups = append(groups, dayGroup{ID: date, Label: formatDayFor(s.languages, language, localTime)})
			currentDate = date
		}
		groups[len(groups)-1].Incidents = append(groups[len(groups)-1].Incidents, s.incidentForLanguage(incident, language))
	}
	return groups
}

type basePage struct {
	TurnstileSiteKey                    string
	Lang                                string
	LanguageTag                         string
	CanonicalLanguageCode               string
	RegisteredLanguageTags              []string
	HomeURL                             string
	AboutURL                            string
	CurrentURL                          string
	Description                         string
	OpenGraphLocale                     string
	OpenGraphLocaleAlternates           []string
	SocialTitle                         string
	SocialType                          string
	SocialImageURL                      string
	SocialImageSecureURL                string
	SocialImageAlt                      string
	Robots                              string
	PublishedTime                       string
	ModifiedTime                        string
	StructuredData                      template.JS
	AIContentMetadata                   template.JS
	AIGeneratedState                    string
	AIModel                             string
	AIMetadataModel                     string
	AIPublicAssistanceVerificationModel string
	AICategoryVerificationModel         string
	AILocationVerificationModel         string
	AITranslationModel                  string
	LanguageAlternates                  []languageLink
	LanguageSwitches                    []languageLink
	CanonicalOrigin                     string
	CanonicalURL                        string
	PreviousCanonicalURL                string
	NextCanonicalURL                    string
	Fixture                             bool
	Review                              bool
	ShowAIDisclosure                    bool
	ShowReviewNotice                    bool
	BuildCommit                         string
	BuildCommitURL                      string
	BuildTime                           string
	BuildTimeLabel                      string
	DocumentModifiedDate                string
}

func structuredPageData(page basePage, pageType string) template.JS {
	websiteID := page.CanonicalOrigin + "/#website"
	webPage := map[string]any{
		"@type": pageType, "@id": page.CanonicalURL + "#webpage", "url": page.CanonicalURL,
		"name": page.SocialTitle, "description": page.Description, "inLanguage": page.LanguageTag,
		"isPartOf": map[string]any{"@id": websiteID},
	}
	if page.DocumentModifiedDate != "" {
		webPage["dateModified"] = page.DocumentModifiedDate
	}
	if page.AIGeneratedState != "false" {
		webPage["digitalSourceType"] = schemaTrainedAlgorithmicMedia
	}
	return structuredJSON(map[string]any{
		"@context": "https://schema.org",
		"@graph": []any{
			map[string]any{
				"@type": "WebSite", "@id": websiteID, "url": page.CanonicalOrigin,
				"name": "MunichBrief", "inLanguage": page.RegisteredLanguageTags,
			},
			webPage,
		},
	})
}

func structuredArticleData(page basePage, incident incidentView) template.JS {
	websiteID := page.CanonicalOrigin + "/#website"
	organizationID := page.CanonicalOrigin + "/#organization"
	article := map[string]any{
		"@type": "Article", "@id": page.CanonicalURL + "#article", "url": page.CanonicalURL,
		"headline": incident.Title, "description": page.Description, "image": page.SocialImageURL,
		"datePublished": page.PublishedTime, "dateModified": page.ModifiedTime, "inLanguage": page.LanguageTag,
		"mainEntityOfPage": page.CanonicalURL, "isBasedOn": incident.Record.SourceURL,
		"author": map[string]any{"@id": organizationID}, "publisher": map[string]any{"@id": organizationID},
		"isPartOf": map[string]any{"@id": websiteID},
	}
	if incident.Record.HasAI {
		article["digitalSourceType"] = schemaTrainedAlgorithmicMedia
	}
	return structuredJSON(map[string]any{
		"@context": "https://schema.org",
		"@graph": []any{
			map[string]any{
				"@type": "WebSite", "@id": websiteID, "url": page.CanonicalOrigin,
				"name": "MunichBrief", "inLanguage": page.RegisteredLanguageTags,
			},
			map[string]any{
				"@type": "Organization", "@id": organizationID, "name": "MunichBrief",
				"url": page.CanonicalOrigin + "/" + page.Lang + "/about",
			},
			article,
		},
	})
}

func structuredJSON(value any) template.JS {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(fmt.Sprintf("marshal structured data: %v", err))
	}
	// encoding/json escapes HTML-sensitive runes, making this safe to embed as
	// a JSON-LD script while template.JS preserves the JSON object itself.
	return template.JS(encoded)
}

type languageLink struct {
	Code        string
	Tag         string
	URL         string
	Label       string
	DisplayName string
}

func (p *basePage) removeLanguage(definition readerLanguage) {
	p.LanguageAlternates = languageLinksWithout(p.LanguageAlternates, definition.Code)
	p.LanguageSwitches = languageLinksWithout(p.LanguageSwitches, definition.Code)
	p.OpenGraphLocaleAlternates = stringsWithout(p.OpenGraphLocaleAlternates, definition.OpenGraphLocale)
}

func languageLinksWithout(links []languageLink, code string) []languageLink {
	filtered := links[:0]
	for _, link := range links {
		if link.Code != code {
			filtered = append(filtered, link)
		}
	}
	return filtered
}

func stringsWithout(values []string, excluded string) []string {
	filtered := values[:0]
	for _, value := range values {
		if value != excluded {
			filtered = append(filtered, value)
		}
	}
	return filtered
}

type incidentView struct {
	AreaURL, CategoryURL      string
	Record                    store.IncidentRecord
	Title                     string
	Summary                   string
	ContentLanguage           string
	Translated                bool
	ProcessingState           string
	ProcessingLabel           string
	CategoryLabel             string
	AreaName                  string
	EventLabel                string
	EventText                 string
	ReportKindLabel           string
	PublicAssistance          bool
	PublicAssistanceLabel     string
	PublicAssistanceTypes     []string
	PublicAssistanceTypesText string
	ProcessingSystem          string
	ProcessingSteps           []processingStepView
	ShowOriginalMessage       bool
}

type processingStepView struct {
	Number        int
	Label         string
	Name          string
	Model         string
	PromptVersion string
	GeneratedAt   *time.Time
}

type timelinePage struct {
	basePage
	View                                                                            string
	PageSize                                                                        int
	Search                                                                          bool
	Filters                                                                         store.ReaderFilters
	FilterFields                                                                    []readerField
	ListURL, FormURL, ClearURL, PublishedURL, IncidentViewURL, PreviousURL, NextURL string
	Pages                                                                           []pageLink
	PageSizes                                                                       []int
	Categories                                                                      []readerChoice
	Areas                                                                           []string
	Neighborhoods                                                                   []neighborhoodChoice
	NeighborhoodsSaved, NeighborhoodsActive                                         bool
	AllDatesURL, TodayURL, WeekURL, AssistanceURL                                   string
	ActiveFilters                                                                   []activeFilter
	First, Last                                                                     int
	Groups                                                                          []dayGroup
	Shown                                                                           int
	Page                                                                            int
	TotalPages                                                                      int
	Total                                                                           int
	Previous                                                                        int
	Next                                                                            int
	HasPrevious                                                                     bool
	HasNext                                                                         bool
}

type neighborhoodChoice struct {
	Name     string
	Selected bool
}

type dayGroup struct {
	TimeLabel string
	ID        string
	Label     string
	Incidents []incidentView
}

type detailPage struct {
	basePage
	Incident            incidentView
	BackURL             string
	CorrectionURL       string
	ShowOriginalSection bool
}

type aboutPage struct {
	basePage
	UpdatedLabel                                    string
	StreetURL, DistrictURL, LicenseURL, Attribution string
}

func (s *Server) preferredLanguage(request *http.Request) string {
	if cookie, err := request.Cookie("munichbrief_language"); err == nil {
		if _, registered := s.languageByCode(cookie.Value); registered {
			return cookie.Value
		}
	}
	return langregistry.PreferredCode(s.languages, request.Header.Get("Accept-Language"))
}

func (s *Server) routeLanguage(request *http.Request) (string, bool) {
	language := strings.SplitN(strings.TrimPrefix(request.URL.Path, "/"), "/", 2)[0]
	_, registered := s.languageByCode(language)
	return language, registered
}

func alternateLanguageURL(value *url.URL, current, alternate string) string {
	currentPrefix := "/" + current
	alternatePrefix := "/" + alternate
	path := value.Path
	if path == currentPrefix {
		path = alternatePrefix
	} else if strings.HasPrefix(path, currentPrefix+"/") {
		path = alternatePrefix + strings.TrimPrefix(path, currentPrefix)
	} else {
		path = alternatePrefix
	}
	return (&url.URL{Path: path, RawQuery: value.RawQuery}).RequestURI()
}

func formatDayFor(definitions []readerLanguage, language string, value time.Time) string {
	if definition, ok := langregistry.ByCode(definitions, language); ok {
		return definition.FormatDay(value)
	}
	return langregistry.Canonical(definitions).FormatDay(value)
}

func formatDateTimeFor(definitions []readerLanguage, language string, value time.Time) string {
	if definition, ok := langregistry.ByCode(definitions, language); ok {
		return definition.FormatDateTime(value)
	}
	return langregistry.Canonical(definitions).FormatDateTime(value)
}

func (s *Server) formatDateTime(language string, value time.Time) string {
	return formatDateTimeFor(s.languages, language, value)
}

func requestedPage(request *http.Request) (int, error) {
	return requestedPageParameter(request, "page")
}

func requestedPageParameter(request *http.Request, parameter string) (int, error) {
	raw := request.URL.Query().Get(parameter)
	if raw == "" {
		return 1, nil
	}
	page, err := strconv.Atoi(raw)
	if err != nil || page < 1 {
		return 0, errors.New("page must be a positive integer")
	}
	return page, nil
}

func incidentURL(language string, id int64) string {
	return fmt.Sprintf("/%s/incidents/%d", language, id)
}

func timelineURL(language string, page int) string {
	path := "/" + language
	if page <= 1 {
		return path
	}
	return (&url.URL{Path: path, RawQuery: url.Values{"page": {strconv.Itoa(page)}}.Encode()}).RequestURI()
}

func excerpt(value string, limit int) string {
	normalized := strings.Join(strings.Fields(value), " ")
	if utf8.RuneCountInString(normalized) <= limit {
		return normalized
	}
	runes := []rune(normalized)
	return strings.TrimSpace(string(runes[:limit])) + "…"
}
