package suites

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	"model-test-platform/server/internal/artifacts"
	assertionengine "model-test-platform/server/internal/assertions"
	"model-test-platform/server/internal/domain"
)

const (
	FixtureKindText  = "text"
	FixtureKindURL   = "url"
	FixtureKindImage = "image"
	FixtureKindAudio = "audio"
	FixtureKindVideo = "video"
	FixtureKindFile  = "file"

	AssertionOwnerTestCaseVersion = "test_case_version"
)

var (
	ErrDatabaseRequired      = errors.New("database is required")
	ErrArtifactStoreRequired = errors.New("artifact store is required")
	ErrInvalidFixtureKind    = errors.New("invalid fixture kind")
	ErrInvalidAssertion      = errors.New("invalid assertion")
	ErrEmptySuiteCases       = errors.New("suite case selection is empty")
)

type Service struct {
	db        *gorm.DB
	artifacts artifacts.Store
	now       func() time.Time
}

func NewService(db *gorm.DB, artifactStore artifacts.Store) *Service {
	return &Service{
		db:        db,
		artifacts: artifactStore,
		now:       func() time.Time { return time.Now().UTC() },
	}
}

type CreateFixtureInput struct {
	Name        string
	Kind        string
	Content     any
	SourceURL   string
	Metadata    map[string]any
	ObjectKey   string
	Body        io.Reader
	ContentType string
	ObjectURI   string
	Checksum    string
	SizeBytes   int64
	ArtifactID  *uint64
	Redaction   string
}

type UpdateFixtureInput struct {
	Name        *string
	Kind        *string
	Content     any
	ContentSet  bool
	SourceURL   *string
	Metadata    map[string]any
	ObjectKey   string
	Body        io.Reader
	ContentType string
	ObjectURI   *string
	Checksum    *string
	SizeBytes   *int64
	ArtifactID  *uint64
	Redaction   string
}

func (s *Service) CreateFixture(ctx context.Context, input CreateFixtureInput) (*domain.Fixture, error) {
	if err := s.requireDB(); err != nil {
		return nil, err
	}
	kind := strings.TrimSpace(input.Kind)
	if err := validateFixtureKind(kind); err != nil {
		return nil, err
	}
	content, err := jsonValue(input.Content)
	if err != nil {
		return nil, err
	}
	fixture := &domain.Fixture{
		Name:      strings.TrimSpace(input.Name),
		Kind:      kind,
		Content:   content,
		SourceURL: strings.TrimSpace(input.SourceURL),
		Metadata:  domain.JSONMap(input.Metadata),
		Checksum:  strings.TrimSpace(input.Checksum),
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		artifactID, checksum, err := s.createFixtureArtifact(ctx, tx, fixture, fixtureArtifactInput{
			Kind:        kind,
			Name:        fixture.Name,
			SourceURL:   fixture.SourceURL,
			Metadata:    input.Metadata,
			ObjectKey:   input.ObjectKey,
			Body:        input.Body,
			ContentType: input.ContentType,
			ObjectURI:   input.ObjectURI,
			Checksum:    input.Checksum,
			SizeBytes:   input.SizeBytes,
			ArtifactID:  input.ArtifactID,
			Redaction:   input.Redaction,
		})
		if err != nil {
			return err
		}
		fixture.ArtifactID = artifactID
		if checksum != "" {
			fixture.Checksum = checksum
		}
		return tx.Create(fixture).Error
	})
	if err != nil {
		return nil, err
	}
	return fixture, nil
}

func (s *Service) UpdateFixture(ctx context.Context, fixtureID uint64, input UpdateFixtureInput) (*domain.Fixture, error) {
	if err := s.requireDB(); err != nil {
		return nil, err
	}
	var fixture domain.Fixture
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("deleted_at IS NULL").First(&fixture, fixtureID).Error; err != nil {
			return err
		}
		if input.Name != nil {
			fixture.Name = strings.TrimSpace(*input.Name)
		}
		if input.Kind != nil {
			kind := strings.TrimSpace(*input.Kind)
			if err := validateFixtureKind(kind); err != nil {
				return err
			}
			fixture.Kind = kind
		}
		if input.ContentSet {
			content, err := jsonValue(input.Content)
			if err != nil {
				return err
			}
			fixture.Content = content
		}
		if input.SourceURL != nil {
			fixture.SourceURL = strings.TrimSpace(*input.SourceURL)
		}
		if input.Metadata != nil {
			fixture.Metadata = domain.JSONMap(input.Metadata)
		}
		if input.Checksum != nil {
			fixture.Checksum = strings.TrimSpace(*input.Checksum)
		}
		if input.Body != nil || input.ObjectURI != nil || input.ArtifactID != nil {
			objectURI := ""
			if input.ObjectURI != nil {
				objectURI = *input.ObjectURI
			}
			size := int64(0)
			if input.SizeBytes != nil {
				size = *input.SizeBytes
			}
			checksum := fixture.Checksum
			if input.Checksum != nil {
				checksum = *input.Checksum
			}
			artifactID, artifactChecksum, err := s.createFixtureArtifact(ctx, tx, &fixture, fixtureArtifactInput{
				Kind:        fixture.Kind,
				Name:        fixture.Name,
				SourceURL:   fixture.SourceURL,
				Metadata:    mapStringAny(fixture.Metadata),
				ObjectKey:   input.ObjectKey,
				Body:        input.Body,
				ContentType: input.ContentType,
				ObjectURI:   objectURI,
				Checksum:    checksum,
				SizeBytes:   size,
				ArtifactID:  input.ArtifactID,
				Redaction:   input.Redaction,
			})
			if err != nil {
				return err
			}
			fixture.ArtifactID = artifactID
			if artifactChecksum != "" {
				fixture.Checksum = artifactChecksum
			}
		}
		return tx.Save(&fixture).Error
	})
	if err != nil {
		return nil, err
	}
	return &fixture, nil
}

func (s *Service) GetFixture(ctx context.Context, fixtureID uint64) (*domain.Fixture, error) {
	if err := s.requireDB(); err != nil {
		return nil, err
	}
	var fixture domain.Fixture
	if err := s.db.WithContext(ctx).Where("deleted_at IS NULL").First(&fixture, fixtureID).Error; err != nil {
		return nil, err
	}
	return &fixture, nil
}

func (s *Service) ListFixtures(ctx context.Context, kind string) ([]domain.Fixture, error) {
	if err := s.requireDB(); err != nil {
		return nil, err
	}
	query := s.db.WithContext(ctx).Where("deleted_at IS NULL")
	if strings.TrimSpace(kind) != "" {
		query = query.Where("kind = ?", strings.TrimSpace(kind))
	}
	var fixtures []domain.Fixture
	if err := query.Order("created_at desc").Find(&fixtures).Error; err != nil {
		return nil, err
	}
	return fixtures, nil
}

func (s *Service) DeleteFixture(ctx context.Context, fixtureID uint64) error {
	if err := s.requireDB(); err != nil {
		return err
	}
	now := s.now()
	return s.db.WithContext(ctx).Model(&domain.Fixture{}).
		Where("id = ? AND deleted_at IS NULL", fixtureID).
		Updates(map[string]any{"deleted_at": &now}).Error
}

type AssertionInput struct {
	Kind      string
	Path      string
	Expected  any
	Config    map[string]any
	SortOrder int
}

type CreateTestCaseInput struct {
	Name            string
	Description     string
	Capability      domain.Capability
	RequestTemplate any
	FixtureRefs     map[string]any
	Assertions      []AssertionInput
	TimeoutMillis   int
	Tags            map[string]any
	CostWeight      float64
	Metadata        map[string]any
	CreatedBy       string
}

type UpdateTestCaseInput struct {
	ID                 uint64
	Name               *string
	Description        *string
	Status             *domain.Status
	Capability         *domain.Capability
	RequestTemplate    any
	RequestTemplateSet bool
	FixtureRefs        map[string]any
	Assertions         []AssertionInput
	AssertionsSet      bool
	TimeoutMillis      *int
	Tags               map[string]any
	CostWeight         *float64
	Metadata           map[string]any
	CreatedBy          string
}

type TestCaseRecord struct {
	Case       domain.TestCase
	Version    domain.TestCaseVersion
	Assertions []domain.Assertion
}

func (s *Service) CreateTestCase(ctx context.Context, input CreateTestCaseInput) (*TestCaseRecord, error) {
	if err := s.requireDB(); err != nil {
		return nil, err
	}
	if err := validateCapability(input.Capability); err != nil {
		return nil, err
	}
	timeout := defaultTimeout(input.TimeoutMillis)
	costWeight := defaultCostWeight(input.CostWeight)
	var record TestCaseRecord
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := validateFixtureRefs(tx, input.FixtureRefs); err != nil {
			return err
		}
		if err := validateAssertionInputs(input.Assertions); err != nil {
			return err
		}
		testCase := domain.TestCase{
			Name:          strings.TrimSpace(input.Name),
			Description:   input.Description,
			Capability:    input.Capability,
			Status:        domain.StatusActive,
			Tags:          domain.JSONMap(input.Tags),
			TimeoutMillis: timeout,
			CostWeight:    costWeight,
			Metadata:      domain.JSONMap(input.Metadata),
		}
		if err := tx.Create(&testCase).Error; err != nil {
			return err
		}
		version, assertions, err := s.createTestCaseVersion(tx, testCase.ID, 1, testCaseVersionDraft{
			Capability:      input.Capability,
			RequestTemplate: input.RequestTemplate,
			FixtureRefs:     input.FixtureRefs,
			Assertions:      input.Assertions,
			TimeoutMillis:   timeout,
			Tags:            input.Tags,
			CostWeight:      costWeight,
			CreatedBy:       input.CreatedBy,
		})
		if err != nil {
			return err
		}
		if err := tx.Model(&domain.TestCase{}).Where("id = ?", testCase.ID).Update("current_version_id", version.ID).Error; err != nil {
			return err
		}
		testCase.CurrentVersionID = &version.ID
		record = TestCaseRecord{Case: testCase, Version: *version, Assertions: assertions}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &record, nil
}

func (s *Service) UpdateTestCase(ctx context.Context, input UpdateTestCaseInput) (*TestCaseRecord, error) {
	if err := s.requireDB(); err != nil {
		return nil, err
	}
	var record TestCaseRecord
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var testCase domain.TestCase
		if err := tx.Where("status <> ? AND deleted_at IS NULL", domain.StatusDeleted).First(&testCase, input.ID).Error; err != nil {
			return err
		}
		current, assertions, err := loadCurrentCaseVersion(tx, testCase)
		if err != nil {
			return err
		}
		if input.Name != nil {
			testCase.Name = strings.TrimSpace(*input.Name)
		}
		if input.Description != nil {
			testCase.Description = *input.Description
		}
		if input.Status != nil {
			if err := validateStatus(*input.Status); err != nil {
				return err
			}
			testCase.Status = *input.Status
		}
		if input.Metadata != nil {
			testCase.Metadata = domain.JSONMap(input.Metadata)
		}

		versioned := input.Capability != nil || input.RequestTemplateSet || input.FixtureRefs != nil || input.AssertionsSet || input.TimeoutMillis != nil || input.Tags != nil || input.CostWeight != nil
		if versioned {
			draft, err := draftFromCaseVersion(current, assertions)
			if err != nil {
				return err
			}
			if input.Capability != nil {
				if err := validateCapability(*input.Capability); err != nil {
					return err
				}
				draft.Capability = *input.Capability
				testCase.Capability = *input.Capability
			}
			if input.RequestTemplateSet {
				draft.RequestTemplate = input.RequestTemplate
			}
			if input.FixtureRefs != nil {
				if err := validateFixtureRefs(tx, input.FixtureRefs); err != nil {
					return err
				}
				draft.FixtureRefs = input.FixtureRefs
			}
			if input.AssertionsSet {
				if err := validateAssertionInputs(input.Assertions); err != nil {
					return err
				}
				draft.Assertions = input.Assertions
			}
			if input.TimeoutMillis != nil {
				draft.TimeoutMillis = defaultTimeout(*input.TimeoutMillis)
				testCase.TimeoutMillis = draft.TimeoutMillis
			}
			if input.Tags != nil {
				draft.Tags = input.Tags
				testCase.Tags = domain.JSONMap(input.Tags)
			}
			if input.CostWeight != nil {
				draft.CostWeight = defaultCostWeight(*input.CostWeight)
				testCase.CostWeight = draft.CostWeight
			}
			draft.CreatedBy = input.CreatedBy
			next, err := nextCaseVersion(tx, testCase.ID)
			if err != nil {
				return err
			}
			version, nextAssertions, err := s.createTestCaseVersion(tx, testCase.ID, next, draft)
			if err != nil {
				return err
			}
			testCase.CurrentVersionID = &version.ID
			current = *version
			assertions = nextAssertions
			if err := refreshFollowingSuiteCases(tx, testCase.ID, version.ID); err != nil {
				return err
			}
		}
		if err := tx.Save(&testCase).Error; err != nil {
			return err
		}
		record = TestCaseRecord{Case: testCase, Version: current, Assertions: assertions}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &record, nil
}

func (s *Service) GetTestCase(ctx context.Context, testCaseID uint64) (*TestCaseRecord, error) {
	if err := s.requireDB(); err != nil {
		return nil, err
	}
	var testCase domain.TestCase
	if err := s.db.WithContext(ctx).Where("status <> ? AND deleted_at IS NULL", domain.StatusDeleted).First(&testCase, testCaseID).Error; err != nil {
		return nil, err
	}
	version, assertions, err := loadCurrentCaseVersion(s.db.WithContext(ctx), testCase)
	if err != nil {
		return nil, err
	}
	return &TestCaseRecord{Case: testCase, Version: version, Assertions: assertions}, nil
}

func (s *Service) ListTestCases(ctx context.Context) ([]domain.TestCase, error) {
	if err := s.requireDB(); err != nil {
		return nil, err
	}
	var cases []domain.TestCase
	if err := s.db.WithContext(ctx).Where("status <> ? AND deleted_at IS NULL", domain.StatusDeleted).Order("created_at desc").Find(&cases).Error; err != nil {
		return nil, err
	}
	return cases, nil
}

func (s *Service) DeleteTestCase(ctx context.Context, testCaseID uint64) error {
	if err := s.requireDB(); err != nil {
		return err
	}
	now := s.now()
	return s.db.WithContext(ctx).Model(&domain.TestCase{}).
		Where("id = ? AND status <> ? AND deleted_at IS NULL", testCaseID, domain.StatusDeleted).
		Updates(map[string]any{"status": domain.StatusDeleted, "deleted_at": &now}).Error
}

type SuiteCaseInput struct {
	TestCaseID        uint64
	TestCaseVersionID uint64
	VersionBinding    domain.SuiteCaseVersionBinding
	SortOrder         int
}

type CreateSuiteInput struct {
	Name              string
	Description       string
	Tags              map[string]any
	Metadata          map[string]any
	CaseSelectors     map[string]any
	TargetSelectors   map[string]any
	Schedule          map[string]any
	ConcurrencyPolicy map[string]any
	BudgetPolicy      map[string]any
	Cases             []SuiteCaseInput
	CreatedBy         string
}

type UpdateSuiteInput struct {
	ID                  uint64
	Name                *string
	Description         *string
	Status              *domain.Status
	Tags                map[string]any
	Metadata            map[string]any
	CaseSelectors       map[string]any
	TargetSelectors     map[string]any
	Schedule            map[string]any
	ConcurrencyPolicy   map[string]any
	BudgetPolicy        map[string]any
	Cases               []SuiteCaseInput
	CasesSet            bool
	VersionSelectorsSet bool
	CreatedBy           string
}

type SuiteRecord struct {
	Suite   domain.Suite
	Version domain.SuiteVersion
	Cases   []domain.SuiteCase
}

func (s *Service) CreateSuite(ctx context.Context, input CreateSuiteInput) (*SuiteRecord, error) {
	if err := s.requireDB(); err != nil {
		return nil, err
	}
	var record SuiteRecord
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		suite := domain.Suite{
			Name:        strings.TrimSpace(input.Name),
			Description: input.Description,
			Status:      domain.StatusActive,
			Tags:        domain.JSONMap(input.Tags),
			Metadata:    domain.JSONMap(input.Metadata),
		}
		if err := tx.Create(&suite).Error; err != nil {
			return err
		}
		version, cases, err := s.createSuiteVersion(tx, suite.ID, 1, suiteVersionDraft{
			CaseSelectors:     input.CaseSelectors,
			TargetSelectors:   input.TargetSelectors,
			Schedule:          input.Schedule,
			ConcurrencyPolicy: input.ConcurrencyPolicy,
			BudgetPolicy:      input.BudgetPolicy,
			Cases:             input.Cases,
			CreatedBy:         input.CreatedBy,
		})
		if err != nil {
			return err
		}
		if err := tx.Model(&domain.Suite{}).Where("id = ?", suite.ID).Update("current_version_id", version.ID).Error; err != nil {
			return err
		}
		suite.CurrentVersionID = &version.ID
		record = SuiteRecord{Suite: suite, Version: *version, Cases: cases}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &record, nil
}

func (s *Service) UpdateSuite(ctx context.Context, input UpdateSuiteInput) (*SuiteRecord, error) {
	if err := s.requireDB(); err != nil {
		return nil, err
	}
	var record SuiteRecord
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var suite domain.Suite
		if err := tx.Where("status <> ? AND deleted_at IS NULL", domain.StatusDeleted).First(&suite, input.ID).Error; err != nil {
			return err
		}
		current, currentCases, err := loadCurrentSuiteVersion(tx, suite)
		if err != nil {
			return err
		}
		if input.Name != nil {
			suite.Name = strings.TrimSpace(*input.Name)
		}
		if input.Description != nil {
			suite.Description = *input.Description
		}
		if input.Status != nil {
			if err := validateStatus(*input.Status); err != nil {
				return err
			}
			suite.Status = *input.Status
		}
		if input.Tags != nil {
			suite.Tags = domain.JSONMap(input.Tags)
		}
		if input.Metadata != nil {
			suite.Metadata = domain.JSONMap(input.Metadata)
		}

		versioned := input.VersionSelectorsSet || input.CasesSet
		if versioned {
			draft := draftFromSuiteVersion(current, currentCases)
			if input.VersionSelectorsSet {
				draft.CaseSelectors = input.CaseSelectors
				draft.TargetSelectors = input.TargetSelectors
				draft.Schedule = input.Schedule
				draft.ConcurrencyPolicy = input.ConcurrencyPolicy
				draft.BudgetPolicy = input.BudgetPolicy
				if !input.CasesSet {
					draft.Cases = nil
				}
			}
			if input.CasesSet {
				draft.Cases = input.Cases
			}
			draft.CreatedBy = input.CreatedBy
			next, err := nextSuiteVersion(tx, suite.ID)
			if err != nil {
				return err
			}
			version, cases, err := s.createSuiteVersion(tx, suite.ID, next, draft)
			if err != nil {
				return err
			}
			suite.CurrentVersionID = &version.ID
			current = *version
			currentCases = cases
		}
		if err := tx.Save(&suite).Error; err != nil {
			return err
		}
		record = SuiteRecord{Suite: suite, Version: current, Cases: currentCases}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &record, nil
}

func (s *Service) GetSuite(ctx context.Context, suiteID uint64) (*SuiteRecord, error) {
	if err := s.requireDB(); err != nil {
		return nil, err
	}
	var suite domain.Suite
	if err := s.db.WithContext(ctx).Where("status <> ? AND deleted_at IS NULL", domain.StatusDeleted).First(&suite, suiteID).Error; err != nil {
		return nil, err
	}
	version, cases, err := loadCurrentSuiteVersion(s.db.WithContext(ctx), suite)
	if err != nil {
		return nil, err
	}
	return &SuiteRecord{Suite: suite, Version: version, Cases: cases}, nil
}

func (s *Service) ListSuites(ctx context.Context) ([]domain.Suite, error) {
	if err := s.requireDB(); err != nil {
		return nil, err
	}
	var suites []domain.Suite
	if err := s.db.WithContext(ctx).Where("status <> ? AND deleted_at IS NULL", domain.StatusDeleted).Order("created_at desc").Find(&suites).Error; err != nil {
		return nil, err
	}
	return suites, nil
}

func (s *Service) DeleteSuite(ctx context.Context, suiteID uint64) error {
	if err := s.requireDB(); err != nil {
		return err
	}
	now := s.now()
	return s.db.WithContext(ctx).Model(&domain.Suite{}).
		Where("id = ? AND status <> ? AND deleted_at IS NULL", suiteID, domain.StatusDeleted).
		Updates(map[string]any{"status": domain.StatusDeleted, "deleted_at": &now}).Error
}

type PreviewInput struct {
	TargetSelectors map[string]any
	CaseSelectors   map[string]any
}

type ExpansionPreview struct {
	SuiteID        uint64
	SuiteVersionID uint64
	TotalCases     int
	TotalJobs      int
	ProviderCount  int
	KeyCount       int
	ModelCount     int
	Capabilities   []domain.Capability
	MediaTasks     int
	ApproxCost     *float64
	Currency       string
	Cases          []CasePreview
	Jobs           []JobPreview
	Warnings       []string
}

type CasePreview struct {
	TestCaseID        uint64
	TestCaseVersionID uint64
	Name              string
	Capability        domain.Capability
	CostWeight        float64
	FixtureIDs        []uint64
}

type JobPreview struct {
	TestCaseID        uint64
	TestCaseVersionID uint64
	ProviderID        uint64
	ProviderKeyID     uint64
	ModelID           uint64
	Capability        domain.Capability
	TargetCandidateID *uint64
	AdapterID         string
	EndpointFamily    string
	InvocationMode    domain.InvocationMode
	ProfileSource     string
	ProfileSnapshot   map[string]any
	EstimatedCost     *float64
	Currency          string
}

func (s *Service) PreviewSuite(ctx context.Context, suiteID uint64, input PreviewInput) (ExpansionPreview, error) {
	if err := s.requireDB(); err != nil {
		return ExpansionPreview{}, err
	}
	var suite domain.Suite
	if err := s.db.WithContext(ctx).Where("status <> ? AND deleted_at IS NULL", domain.StatusDeleted).First(&suite, suiteID).Error; err != nil {
		return ExpansionPreview{}, err
	}
	version, _, err := loadCurrentSuiteVersion(s.db.WithContext(ctx), suite)
	if err != nil {
		return ExpansionPreview{}, err
	}
	return s.PreviewSuiteVersion(ctx, version.ID, input)
}

func (s *Service) PreviewSuiteVersion(ctx context.Context, suiteVersionID uint64, input PreviewInput) (ExpansionPreview, error) {
	if err := s.requireDB(); err != nil {
		return ExpansionPreview{}, err
	}
	var version domain.SuiteVersion
	if err := s.db.WithContext(ctx).First(&version, suiteVersionID).Error; err != nil {
		return ExpansionPreview{}, err
	}
	cases, err := s.casesForSuiteVersion(s.db.WithContext(ctx), version, input.CaseSelectors)
	if err != nil {
		return ExpansionPreview{}, err
	}
	targetSelectors := mapStringAny(version.TargetSelectors)
	if input.TargetSelectors != nil {
		targetSelectors = input.TargetSelectors
	}
	targets, err := s.expansionTargets(ctx, targetSelectors)
	if err != nil {
		return ExpansionPreview{}, err
	}
	preview := ExpansionPreview{
		SuiteID:        version.SuiteID,
		SuiteVersionID: version.ID,
		TotalCases:     len(cases),
		Currency:       "USD",
		Cases:          make([]CasePreview, 0, len(cases)),
		Jobs:           []JobPreview{},
	}
	capabilitySet := map[domain.Capability]struct{}{}
	providers := map[uint64]struct{}{}
	keys := map[uint64]struct{}{}
	models := map[uint64]struct{}{}
	knownCost := false
	mixedCurrency := false
	var totalCost float64
	for _, selectedCase := range cases {
		fixtureIDs := fixtureIDsFromRefs(mapStringAny(selectedCase.Version.FixtureRefs))
		preview.Cases = append(preview.Cases, CasePreview{
			TestCaseID:        selectedCase.Case.ID,
			TestCaseVersionID: selectedCase.Version.ID,
			Name:              selectedCase.Case.Name,
			Capability:        selectedCase.Version.Capability,
			CostWeight:        selectedCase.Version.CostWeight,
			FixtureIDs:        fixtureIDs,
		})
		capabilitySet[selectedCase.Version.Capability] = struct{}{}
		mediaCase := isMediaCapability(selectedCase.Version.Capability) || s.caseHasMediaFixture(ctx, fixtureIDs)
		for _, target := range targets {
			if target.Capability != selectedCase.Version.Capability {
				continue
			}
			if !s.keyModelAllowed(ctx, target.ProviderKeyID, target.ModelID) {
				continue
			}
			estimatedCost, currency := s.estimatePreviewCost(ctx, selectedCase.Version, target.ModelID)
			if estimatedCost != nil {
				knownCost = true
				totalCost += *estimatedCost
				if preview.Currency == "" {
					preview.Currency = currency
				} else if currency != "" && preview.Currency != currency {
					mixedCurrency = true
				}
			}
			preview.Jobs = append(preview.Jobs, JobPreview{
				TestCaseID:        selectedCase.Case.ID,
				TestCaseVersionID: selectedCase.Version.ID,
				ProviderID:        target.ProviderID,
				ProviderKeyID:     target.ProviderKeyID,
				ModelID:           target.ModelID,
				Capability:        target.Capability,
				EstimatedCost:     estimatedCost,
				Currency:          currency,
			})
			if mediaCase {
				preview.MediaTasks++
			}
			providers[target.ProviderID] = struct{}{}
			keys[target.ProviderKeyID] = struct{}{}
			models[target.ModelID] = struct{}{}
		}
	}
	if knownCost {
		preview.ApproxCost = &totalCost
	}
	if mixedCurrency {
		preview.Currency = "mixed"
	}
	preview.TotalJobs = len(preview.Jobs)
	preview.ProviderCount = len(providers)
	preview.KeyCount = len(keys)
	preview.ModelCount = len(models)
	preview.Capabilities = sortedCapabilities(capabilitySet)
	if len(cases) > 0 && preview.TotalJobs == 0 {
		preview.Warnings = append(preview.Warnings, "no runnable targets matched suite cases and selectors")
	}
	return preview, nil
}

type fixtureArtifactInput struct {
	Kind        string
	Name        string
	SourceURL   string
	Metadata    map[string]any
	ObjectKey   string
	Body        io.Reader
	ContentType string
	ObjectURI   string
	Checksum    string
	SizeBytes   int64
	ArtifactID  *uint64
	Redaction   string
}

func (s *Service) createFixtureArtifact(ctx context.Context, tx *gorm.DB, fixture *domain.Fixture, input fixtureArtifactInput) (*uint64, string, error) {
	if input.ArtifactID != nil {
		var artifact domain.Artifact
		if err := tx.Where("deleted_at IS NULL").First(&artifact, *input.ArtifactID).Error; err != nil {
			return nil, "", err
		}
		return input.ArtifactID, artifact.Checksum, nil
	}
	if input.Body == nil && strings.TrimSpace(input.ObjectURI) == "" {
		return nil, "", nil
	}
	objectURI := strings.TrimSpace(input.ObjectURI)
	checksum := strings.TrimSpace(input.Checksum)
	size := input.SizeBytes
	if input.Body != nil {
		if s.artifacts == nil {
			return nil, "", ErrArtifactStoreRequired
		}
		result, err := s.artifacts.Put(ctx, artifacts.PutRequest{
			Key:         firstNonEmpty(input.ObjectKey, generatedFixtureObjectKey(input.Kind, input.Name, s.now())),
			Body:        input.Body,
			ContentType: input.ContentType,
			Metadata:    stringMetadata(input.Metadata),
		})
		if err != nil {
			return nil, "", err
		}
		objectURI = result.ObjectURI
		checksum = result.Checksum
		size = result.SizeBytes
	}
	artifact := domain.Artifact{
		Kind:           artifactKindForFixture(input.Kind),
		ObjectURI:      objectURI,
		MimeType:       input.ContentType,
		SizeBytes:      size,
		Checksum:       checksum,
		RedactionState: firstNonEmpty(input.Redaction, "redacted"),
		SourceURL:      input.SourceURL,
		Metadata:       domain.JSONMap(input.Metadata),
	}
	if artifact.Checksum == "" && fixture != nil && len(fixture.Content) > 0 {
		sum := sha256.Sum256(fixture.Content)
		artifact.Checksum = hex.EncodeToString(sum[:])
	}
	if err := tx.Create(&artifact).Error; err != nil {
		return nil, "", err
	}
	return &artifact.ID, artifact.Checksum, nil
}

type testCaseVersionDraft struct {
	Capability      domain.Capability
	RequestTemplate any
	FixtureRefs     map[string]any
	Assertions      []AssertionInput
	TimeoutMillis   int
	Tags            map[string]any
	CostWeight      float64
	CreatedBy       string
}

func (s *Service) createTestCaseVersion(tx *gorm.DB, testCaseID uint64, versionNo int, draft testCaseVersionDraft) (*domain.TestCaseVersion, []domain.Assertion, error) {
	requestTemplate, err := jsonValue(draft.RequestTemplate)
	if err != nil {
		return nil, nil, err
	}
	version := &domain.TestCaseVersion{
		TestCaseID:      testCaseID,
		Version:         versionNo,
		Capability:      draft.Capability,
		RequestTemplate: requestTemplate,
		FixtureRefs:     domain.JSONMap(draft.FixtureRefs),
		TimeoutMillis:   defaultTimeout(draft.TimeoutMillis),
		Tags:            domain.JSONMap(draft.Tags),
		CostWeight:      defaultCostWeight(draft.CostWeight),
		CreatedBy:       draft.CreatedBy,
		CreatedAt:       s.now(),
	}
	if err := tx.Create(version).Error; err != nil {
		return nil, nil, err
	}
	assertions := make([]domain.Assertion, 0, len(draft.Assertions))
	assertionIDs := make([]uint64, 0, len(draft.Assertions))
	for idx, item := range draft.Assertions {
		expected, err := jsonValue(item.Expected)
		if err != nil {
			return nil, nil, err
		}
		sortOrder := item.SortOrder
		if sortOrder == 0 {
			sortOrder = idx + 1
		}
		assertion := domain.Assertion{
			OwnerType: AssertionOwnerTestCaseVersion,
			OwnerID:   version.ID,
			Kind:      strings.TrimSpace(item.Kind),
			Path:      strings.TrimSpace(item.Path),
			Expected:  expected,
			Config:    domain.JSONMap(item.Config),
			SortOrder: sortOrder,
		}
		if err := tx.Create(&assertion).Error; err != nil {
			return nil, nil, err
		}
		assertions = append(assertions, assertion)
		assertionIDs = append(assertionIDs, assertion.ID)
	}
	version.AssertionRefs = datatypes.JSONMap{
		"owner_type":      AssertionOwnerTestCaseVersion,
		"owner_id":        version.ID,
		"assertion_ids":   uint64SliceAny(assertionIDs),
		"assertion_count": len(assertionIDs),
	}
	if err := tx.Model(&domain.TestCaseVersion{}).Where("id = ?", version.ID).Update("assertion_refs", version.AssertionRefs).Error; err != nil {
		return nil, nil, err
	}
	return version, assertions, nil
}

type suiteVersionDraft struct {
	CaseSelectors     map[string]any
	TargetSelectors   map[string]any
	Schedule          map[string]any
	ConcurrencyPolicy map[string]any
	BudgetPolicy      map[string]any
	Cases             []SuiteCaseInput
	CreatedBy         string
}

func (s *Service) createSuiteVersion(tx *gorm.DB, suiteID uint64, versionNo int, draft suiteVersionDraft) (*domain.SuiteVersion, []domain.SuiteCase, error) {
	version := &domain.SuiteVersion{
		SuiteID:           suiteID,
		Version:           versionNo,
		CaseSelectors:     domain.JSONMap(draft.CaseSelectors),
		TargetSelectors:   domain.JSONMap(draft.TargetSelectors),
		Schedule:          domain.JSONMap(draft.Schedule),
		ConcurrencyPolicy: domain.JSONMap(draft.ConcurrencyPolicy),
		BudgetPolicy:      domain.JSONMap(draft.BudgetPolicy),
		CreatedBy:         draft.CreatedBy,
		CreatedAt:         s.now(),
	}
	if err := tx.Create(version).Error; err != nil {
		return nil, nil, err
	}
	cases, err := s.resolveSuiteCases(tx, version.ID, draft.Cases, draft.CaseSelectors)
	if err != nil {
		return nil, nil, err
	}
	if len(cases) == 0 {
		return nil, nil, ErrEmptySuiteCases
	}
	for idx := range cases {
		cases[idx].SuiteVersionID = version.ID
		if cases[idx].SortOrder == 0 {
			cases[idx].SortOrder = idx + 1
		}
		cases[idx].CreatedAt = s.now()
		if err := tx.Create(&cases[idx]).Error; err != nil {
			return nil, nil, err
		}
	}
	return version, cases, nil
}

type selectedCase struct {
	Case    domain.TestCase
	Version domain.TestCaseVersion
}

func (s *Service) casesForSuiteVersion(tx *gorm.DB, version domain.SuiteVersion, overrideSelectors map[string]any) ([]selectedCase, error) {
	selectors := mapStringAny(version.CaseSelectors)
	if overrideSelectors != nil {
		selectors = overrideSelectors
	}
	var suiteCases []domain.SuiteCase
	if overrideSelectors == nil {
		if err := tx.Where("suite_version_id = ?", version.ID).Order("sort_order asc, id asc").Find(&suiteCases).Error; err != nil {
			return nil, err
		}
	}
	if len(suiteCases) == 0 {
		resolved, err := s.resolveSuiteCases(tx, version.ID, nil, selectors)
		if err != nil {
			return nil, err
		}
		suiteCases = resolved
	}
	out := make([]selectedCase, 0, len(suiteCases))
	for _, suiteCase := range suiteCases {
		var testCase domain.TestCase
		if err := tx.Where("status <> ? AND deleted_at IS NULL", domain.StatusDeleted).First(&testCase, suiteCase.TestCaseID).Error; err != nil {
			return nil, err
		}
		versionID := suiteCase.TestCaseVersionID
		if suiteCase.VersionBinding != domain.SuiteCaseVersionPinned && testCase.CurrentVersionID != nil {
			versionID = *testCase.CurrentVersionID
		}
		var version domain.TestCaseVersion
		if err := tx.First(&version, versionID).Error; err != nil {
			return nil, err
		}
		out = append(out, selectedCase{Case: testCase, Version: version})
	}
	return out, nil
}

func (s *Service) resolveSuiteCases(tx *gorm.DB, suiteVersionID uint64, explicit []SuiteCaseInput, selectors map[string]any) ([]domain.SuiteCase, error) {
	selected := map[uint64]domain.SuiteCase{}
	order := 1
	for _, item := range explicit {
		testCase, version, err := loadCaseAndVersion(tx, item.TestCaseID, item.TestCaseVersionID)
		if err != nil {
			return nil, err
		}
		sortOrder := item.SortOrder
		if sortOrder == 0 {
			sortOrder = order
		}
		selected[testCase.ID] = domain.SuiteCase{
			SuiteVersionID:    suiteVersionID,
			TestCaseID:        testCase.ID,
			TestCaseVersionID: version.ID,
			VersionBinding:    suiteCaseVersionBinding(item),
			SortOrder:         sortOrder,
		}
		order++
	}
	if len(selectors) > 0 {
		cases, err := selectCasesBySelectors(tx, selectors)
		if err != nil {
			return nil, err
		}
		for _, testCase := range cases {
			if _, exists := selected[testCase.ID]; exists {
				continue
			}
			if testCase.CurrentVersionID == nil {
				continue
			}
			selected[testCase.ID] = domain.SuiteCase{
				SuiteVersionID:    suiteVersionID,
				TestCaseID:        testCase.ID,
				TestCaseVersionID: *testCase.CurrentVersionID,
				VersionBinding:    domain.SuiteCaseVersionFollowLatest,
				SortOrder:         order,
			}
			order++
		}
	}
	out := make([]domain.SuiteCase, 0, len(selected))
	for _, item := range selected {
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SortOrder == out[j].SortOrder {
			return out[i].TestCaseID < out[j].TestCaseID
		}
		return out[i].SortOrder < out[j].SortOrder
	})
	return out, nil
}

type expansionTarget struct {
	ProviderID    uint64
	ProviderKeyID uint64
	ModelID       uint64
	Capability    domain.Capability
}

func (s *Service) expansionTargets(ctx context.Context, selectors map[string]any) ([]expansionTarget, error) {
	var providers []domain.Provider
	if err := s.db.WithContext(ctx).Where("status = ? AND deleted_at IS NULL", domain.StatusActive).Find(&providers).Error; err != nil {
		return nil, err
	}
	var keys []domain.ProviderKey
	if err := s.db.WithContext(ctx).Where("status = ? AND deleted_at IS NULL", domain.StatusActive).Find(&keys).Error; err != nil {
		return nil, err
	}
	var models []domain.Model
	if err := s.db.WithContext(ctx).Where("status = ? AND deleted_at IS NULL", domain.StatusActive).Find(&models).Error; err != nil {
		return nil, err
	}
	var capabilities []domain.ModelCapability
	if err := s.db.WithContext(ctx).Where("probe_status NOT IN ? AND deleted_at IS NULL", []domain.ProbeStatus{domain.ProbeFailed, domain.ProbeUnsupported}).Find(&capabilities).Error; err != nil {
		return nil, err
	}
	providerByID := map[uint64]domain.Provider{}
	for _, provider := range providers {
		if matchesProviderSelector(provider, selectors) {
			providerByID[provider.ID] = provider
		}
	}
	keysByProvider := map[uint64][]domain.ProviderKey{}
	for _, key := range keys {
		if _, ok := providerByID[key.ProviderID]; !ok {
			continue
		}
		if matchesKeySelector(key, selectors) {
			keysByProvider[key.ProviderID] = append(keysByProvider[key.ProviderID], key)
		}
	}
	modelByID := map[uint64]domain.Model{}
	for _, model := range models {
		if _, ok := providerByID[model.ProviderID]; !ok {
			continue
		}
		if matchesModelSelector(model, selectors) {
			modelByID[model.ID] = model
		}
	}
	var targets []expansionTarget
	for _, capability := range capabilities {
		model, ok := modelByID[capability.ModelID]
		if !ok {
			continue
		}
		if !matchesCapabilitySelector(capability.Capability, selectors) {
			continue
		}
		for _, key := range keysByProvider[model.ProviderID] {
			targets = append(targets, expansionTarget{
				ProviderID:    model.ProviderID,
				ProviderKeyID: key.ID,
				ModelID:       model.ID,
				Capability:    capability.Capability,
			})
		}
	}
	sort.Slice(targets, func(i, j int) bool {
		if targets[i].ProviderID != targets[j].ProviderID {
			return targets[i].ProviderID < targets[j].ProviderID
		}
		if targets[i].ModelID != targets[j].ModelID {
			return targets[i].ModelID < targets[j].ModelID
		}
		if targets[i].ProviderKeyID != targets[j].ProviderKeyID {
			return targets[i].ProviderKeyID < targets[j].ProviderKeyID
		}
		return targets[i].Capability < targets[j].Capability
	})
	return targets, nil
}

func (s *Service) keyModelAllowed(ctx context.Context, providerKeyID uint64, modelID uint64) bool {
	var availability domain.KeyModelAvailability
	err := s.db.WithContext(ctx).
		Where("provider_key_id = ? AND model_id = ? AND deleted_at IS NULL", providerKeyID, modelID).
		First(&availability).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return true
	}
	if err != nil {
		return false
	}
	if !availability.Available {
		return false
	}
	return availability.Status != domain.ProbeFailed && availability.Status != domain.ProbeUnsupported
}

func (s *Service) estimatePreviewCost(ctx context.Context, version domain.TestCaseVersion, modelID uint64) (*float64, string) {
	var pricing domain.ModelPricing
	if err := s.db.WithContext(ctx).Where("model_id = ? AND deleted_at IS NULL", modelID).First(&pricing).Error; err != nil {
		return nil, ""
	}
	currency := firstNonEmpty(pricing.Currency, "USD")
	weight := defaultCostWeight(version.CostWeight)
	var amount *float64
	switch version.Capability {
	case domain.CapabilityImage:
		amount = pricing.ImageUnitPrice
	case domain.CapabilityAudio:
		amount = pricing.AudioSecondUnitPrice
	case domain.CapabilityVideo:
		amount = pricing.VideoSecondUnitPrice
	default:
		if pricing.InputTokenUnitPrice != nil && pricing.OutputTokenUnitPrice != nil {
			sum := *pricing.InputTokenUnitPrice + *pricing.OutputTokenUnitPrice
			amount = &sum
		} else if pricing.InputTokenUnitPrice != nil {
			amount = pricing.InputTokenUnitPrice
		}
	}
	if amount == nil {
		return nil, currency
	}
	total := *amount * weight
	return &total, currency
}

func (s *Service) caseHasMediaFixture(ctx context.Context, ids []uint64) bool {
	if len(ids) == 0 {
		return false
	}
	var count int64
	if err := s.db.WithContext(ctx).Model(&domain.Fixture{}).
		Where("id IN ? AND kind IN ? AND deleted_at IS NULL", ids, []string{FixtureKindImage, FixtureKindAudio, FixtureKindVideo, FixtureKindFile}).
		Count(&count).Error; err != nil {
		return false
	}
	return count > 0
}

func (s *Service) requireDB() error {
	if s == nil || s.db == nil {
		return ErrDatabaseRequired
	}
	return nil
}

func validateFixtureKind(kind string) error {
	switch kind {
	case FixtureKindText, FixtureKindURL, FixtureKindImage, FixtureKindAudio, FixtureKindVideo, FixtureKindFile:
		return nil
	default:
		return fmt.Errorf("%w: %s", ErrInvalidFixtureKind, kind)
	}
}

func validateCapability(capability domain.Capability) error {
	switch capability {
	case domain.CapabilityChat, domain.CapabilityChatStream, domain.CapabilityEmbedding, domain.CapabilityVision, domain.CapabilityImage, domain.CapabilityAudio, domain.CapabilityVideo, domain.CapabilityAsyncTask, domain.CapabilityFunctionTools:
		return nil
	default:
		return fmt.Errorf("invalid capability %q", capability)
	}
}

func validateStatus(status domain.Status) error {
	switch status {
	case domain.StatusPending, domain.StatusActive, domain.StatusDisabled, domain.StatusUnhealthy, domain.StatusDeleted:
		return nil
	default:
		return fmt.Errorf("invalid status %q", status)
	}
}

func validateFixtureRefs(tx *gorm.DB, refs map[string]any) error {
	ids := fixtureIDsFromRefs(refs)
	for _, id := range ids {
		var count int64
		if err := tx.Model(&domain.Fixture{}).Where("id = ? AND deleted_at IS NULL", id).Count(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			return fmt.Errorf("fixture %d not found", id)
		}
	}
	return nil
}

func validateAssertionInputs(items []AssertionInput) error {
	for _, item := range items {
		kind := strings.TrimSpace(item.Kind)
		switch kind {
		case assertionengine.KindContains, assertionengine.KindJSONPath, assertionengine.KindUsageField, assertionengine.KindArtifactExists, assertionengine.KindErrorClass:
			continue
		case assertionengine.KindRegex:
			pattern := expectedString(item.Expected)
			if _, err := regexp.Compile(pattern); err != nil {
				return fmt.Errorf("%w: invalid regex: %v", ErrInvalidAssertion, err)
			}
		case assertionengine.KindStatusCode:
			if _, err := strconv.Atoi(expectedString(item.Expected)); err != nil {
				return fmt.Errorf("%w: invalid status code: %v", ErrInvalidAssertion, err)
			}
		case assertionengine.KindJSONSchema:
			var schema any
			raw, err := jsonValue(item.Expected)
			if err != nil {
				return err
			}
			if err := json.Unmarshal(raw, &schema); err != nil {
				return fmt.Errorf("%w: invalid JSON schema payload: %v", ErrInvalidAssertion, err)
			}
			compiler := jsonschema.NewCompiler()
			compiler.DefaultDraft(jsonschema.Draft2020)
			if err := compiler.AddResource("assertion-schema.json", schema); err != nil {
				return fmt.Errorf("%w: invalid JSON schema: %v", ErrInvalidAssertion, err)
			}
			if _, err := compiler.Compile("assertion-schema.json"); err != nil {
				return fmt.Errorf("%w: invalid JSON schema: %v", ErrInvalidAssertion, err)
			}
		default:
			return fmt.Errorf("%w: unsupported kind %q", ErrInvalidAssertion, kind)
		}
	}
	return nil
}

func loadCurrentCaseVersion(tx *gorm.DB, testCase domain.TestCase) (domain.TestCaseVersion, []domain.Assertion, error) {
	var version domain.TestCaseVersion
	query := tx
	if testCase.CurrentVersionID != nil {
		query = query.Where("id = ?", *testCase.CurrentVersionID)
	} else {
		query = query.Where("test_case_id = ?", testCase.ID).Order("version desc")
	}
	if err := query.First(&version).Error; err != nil {
		return domain.TestCaseVersion{}, nil, err
	}
	var assertions []domain.Assertion
	if err := tx.Where("owner_type = ? AND owner_id = ? AND deleted_at IS NULL", AssertionOwnerTestCaseVersion, version.ID).Order("sort_order asc, id asc").Find(&assertions).Error; err != nil {
		return domain.TestCaseVersion{}, nil, err
	}
	return version, assertions, nil
}

func loadCurrentSuiteVersion(tx *gorm.DB, suite domain.Suite) (domain.SuiteVersion, []domain.SuiteCase, error) {
	var version domain.SuiteVersion
	query := tx
	if suite.CurrentVersionID != nil {
		query = query.Where("id = ?", *suite.CurrentVersionID)
	} else {
		query = query.Where("suite_id = ?", suite.ID).Order("version desc")
	}
	if err := query.First(&version).Error; err != nil {
		return domain.SuiteVersion{}, nil, err
	}
	var cases []domain.SuiteCase
	if err := tx.Where("suite_version_id = ?", version.ID).Order("sort_order asc, id asc").Find(&cases).Error; err != nil {
		return domain.SuiteVersion{}, nil, err
	}
	return version, cases, nil
}

func loadCaseAndVersion(tx *gorm.DB, testCaseID uint64, versionID uint64) (domain.TestCase, domain.TestCaseVersion, error) {
	var testCase domain.TestCase
	if err := tx.Where("status <> ? AND deleted_at IS NULL", domain.StatusDeleted).First(&testCase, testCaseID).Error; err != nil {
		return domain.TestCase{}, domain.TestCaseVersion{}, err
	}
	if versionID == 0 {
		if testCase.CurrentVersionID == nil {
			return domain.TestCase{}, domain.TestCaseVersion{}, fmt.Errorf("test case %d has no current version", testCase.ID)
		}
		versionID = *testCase.CurrentVersionID
	}
	var version domain.TestCaseVersion
	if err := tx.Where("test_case_id = ?", testCase.ID).First(&version, versionID).Error; err != nil {
		return domain.TestCase{}, domain.TestCaseVersion{}, err
	}
	return testCase, version, nil
}

func suiteCaseVersionBinding(input SuiteCaseInput) domain.SuiteCaseVersionBinding {
	if input.VersionBinding == domain.SuiteCaseVersionPinned {
		return domain.SuiteCaseVersionPinned
	}
	if input.TestCaseVersionID != 0 {
		return domain.SuiteCaseVersionPinned
	}
	return domain.SuiteCaseVersionFollowLatest
}

func refreshFollowingSuiteCases(tx *gorm.DB, testCaseID uint64, versionID uint64) error {
	return tx.Model(&domain.SuiteCase{}).
		Where("test_case_id = ? AND (version_binding = ? OR version_binding = '' OR version_binding IS NULL)", testCaseID, domain.SuiteCaseVersionFollowLatest).
		Update("test_case_version_id", versionID).Error
}

func nextCaseVersion(tx *gorm.DB, testCaseID uint64) (int, error) {
	var maxVersion int
	if err := tx.Model(&domain.TestCaseVersion{}).Where("test_case_id = ?", testCaseID).Select("COALESCE(MAX(version), 0)").Scan(&maxVersion).Error; err != nil {
		return 0, err
	}
	return maxVersion + 1, nil
}

func nextSuiteVersion(tx *gorm.DB, suiteID uint64) (int, error) {
	var maxVersion int
	if err := tx.Model(&domain.SuiteVersion{}).Where("suite_id = ?", suiteID).Select("COALESCE(MAX(version), 0)").Scan(&maxVersion).Error; err != nil {
		return 0, err
	}
	return maxVersion + 1, nil
}

func draftFromCaseVersion(version domain.TestCaseVersion, assertions []domain.Assertion) (testCaseVersionDraft, error) {
	requestTemplate, err := jsonAny(version.RequestTemplate)
	if err != nil {
		return testCaseVersionDraft{}, err
	}
	items := make([]AssertionInput, 0, len(assertions))
	for _, assertion := range assertions {
		expected, err := jsonAny(assertion.Expected)
		if err != nil {
			return testCaseVersionDraft{}, err
		}
		items = append(items, AssertionInput{
			Kind:      assertion.Kind,
			Path:      assertion.Path,
			Expected:  expected,
			Config:    mapStringAny(assertion.Config),
			SortOrder: assertion.SortOrder,
		})
	}
	return testCaseVersionDraft{
		Capability:      version.Capability,
		RequestTemplate: requestTemplate,
		FixtureRefs:     mapStringAny(version.FixtureRefs),
		Assertions:      items,
		TimeoutMillis:   version.TimeoutMillis,
		Tags:            mapStringAny(version.Tags),
		CostWeight:      version.CostWeight,
	}, nil
}

func draftFromSuiteVersion(version domain.SuiteVersion, cases []domain.SuiteCase) suiteVersionDraft {
	outCases := make([]SuiteCaseInput, 0, len(cases))
	for _, item := range cases {
		outCases = append(outCases, SuiteCaseInput{
			TestCaseID:        item.TestCaseID,
			TestCaseVersionID: item.TestCaseVersionID,
			VersionBinding:    item.VersionBinding,
			SortOrder:         item.SortOrder,
		})
	}
	return suiteVersionDraft{
		CaseSelectors:     mapStringAny(version.CaseSelectors),
		TargetSelectors:   mapStringAny(version.TargetSelectors),
		Schedule:          mapStringAny(version.Schedule),
		ConcurrencyPolicy: mapStringAny(version.ConcurrencyPolicy),
		BudgetPolicy:      mapStringAny(version.BudgetPolicy),
		Cases:             outCases,
		CreatedBy:         version.CreatedBy,
	}
}

func selectCasesBySelectors(tx *gorm.DB, selectors map[string]any) ([]domain.TestCase, error) {
	var cases []domain.TestCase
	if err := tx.Where("status <> ? AND deleted_at IS NULL", domain.StatusDeleted).Find(&cases).Error; err != nil {
		return nil, err
	}
	out := make([]domain.TestCase, 0, len(cases))
	for _, testCase := range cases {
		if matchesCaseSelector(testCase, selectors) {
			out = append(out, testCase)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name == out[j].Name {
			return out[i].ID < out[j].ID
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func matchesCaseSelector(testCase domain.TestCase, selectors map[string]any) bool {
	if !matchesUintSelector(testCase.ID, selectors, "case_ids", "test_case_ids", "ids") {
		return false
	}
	if !matchesStringSelector(string(testCase.Capability), selectors, "capabilities", "capability") {
		return false
	}
	if !matchesStringSelector(string(testCase.Status), selectors, "statuses", "status") {
		return false
	}
	if tags := selectorStrings(selectors, "tags", "tag"); len(tags) > 0 {
		for _, tag := range tags {
			if _, ok := testCase.Tags[tag]; !ok {
				return false
			}
		}
	}
	return true
}

func matchesProviderSelector(provider domain.Provider, selectors map[string]any) bool {
	return matchesUintSelector(provider.ID, selectors, "provider_ids", "providerIds", "providers") &&
		matchesStringSelector(provider.Name, selectors, "provider_names", "providerNames") &&
		matchesStringSelector(string(provider.Protocol), selectors, "protocols", "provider_protocols")
}

func matchesKeySelector(key domain.ProviderKey, selectors map[string]any) bool {
	return matchesUintSelector(key.ID, selectors, "provider_key_ids", "providerKeyIds", "key_ids", "keys")
}

func matchesModelSelector(model domain.Model, selectors map[string]any) bool {
	return matchesUintSelector(model.ID, selectors, "model_ids", "modelIds", "models") &&
		matchesStringSelector(model.ExternalID, selectors, "external_model_ids", "externalModelIds", "model_external_ids") &&
		matchesStringSelector(model.Family, selectors, "families", "model_families")
}

func matchesCapabilitySelector(capability domain.Capability, selectors map[string]any) bool {
	return matchesStringSelector(string(capability), selectors, "capabilities", "capability")
}

func matchesUintSelector(value uint64, selectors map[string]any, keys ...string) bool {
	values := selectorUint64s(selectors, keys...)
	if len(values) == 0 {
		return true
	}
	_, ok := values[value]
	return ok
}

func matchesStringSelector(value string, selectors map[string]any, keys ...string) bool {
	values := selectorStringSet(selectors, keys...)
	if len(values) == 0 {
		return true
	}
	_, ok := values[value]
	return ok
}

func selectorUint64s(selectors map[string]any, keys ...string) map[uint64]struct{} {
	out := map[uint64]struct{}{}
	for _, key := range keys {
		for _, value := range asSlice(selectors[key]) {
			if id, ok := toUint64(value); ok {
				out[id] = struct{}{}
			}
		}
	}
	return out
}

func selectorStringSet(selectors map[string]any, keys ...string) map[string]struct{} {
	out := map[string]struct{}{}
	for _, value := range selectorStrings(selectors, keys...) {
		out[value] = struct{}{}
	}
	return out
}

func selectorStrings(selectors map[string]any, keys ...string) []string {
	var out []string
	for _, key := range keys {
		for _, value := range asSlice(selectors[key]) {
			switch typed := value.(type) {
			case string:
				if strings.TrimSpace(typed) != "" {
					out = append(out, strings.TrimSpace(typed))
				}
			case domain.Capability:
				out = append(out, string(typed))
			case domain.Status:
				out = append(out, string(typed))
			case domain.ProtocolType:
				out = append(out, string(typed))
			}
		}
	}
	return out
}

func asSlice(value any) []any {
	if value == nil {
		return nil
	}
	switch typed := value.(type) {
	case []any:
		return typed
	case []uint64:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, item)
		}
		return out
	case []int:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, item)
		}
		return out
	case []string:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, item)
		}
		return out
	case []domain.Capability:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, item)
		}
		return out
	default:
		return []any{value}
	}
}

func fixtureIDsFromRefs(refs map[string]any) []uint64 {
	ids := map[uint64]struct{}{}
	var walkFixtureValue func(any)
	var walkFixtureContainer func(any)
	walkFixtureValue = func(value any) {
		switch typed := value.(type) {
		case map[string]any:
			for key, child := range typed {
				if key == "id" || key == "fixture_id" || key == "fixtureId" {
					if id, ok := toUint64(child); ok {
						ids[id] = struct{}{}
					}
					continue
				}
				if strings.Contains(strings.ToLower(key), "fixture") {
					walkFixtureValue(child)
				}
			}
		case datatypes.JSONMap:
			walkFixtureValue(map[string]any(typed))
		case []any:
			for _, child := range typed {
				walkFixtureValue(child)
			}
		case []uint64:
			for _, id := range typed {
				ids[id] = struct{}{}
			}
		case []int:
			for _, id := range typed {
				if id > 0 {
					ids[uint64(id)] = struct{}{}
				}
			}
		case []string:
			for _, id := range typed {
				if parsed, ok := toUint64(id); ok {
					ids[parsed] = struct{}{}
				}
			}
		default:
			if id, ok := toUint64(typed); ok {
				ids[id] = struct{}{}
			}
		}
	}
	walkFixtureContainer = func(value any) {
		switch typed := value.(type) {
		case map[string]any:
			for key, child := range typed {
				lowerKey := strings.ToLower(key)
				if lowerKey == "id" || lowerKey == "fixture_id" || lowerKey == "fixtureid" || strings.Contains(lowerKey, "fixture") {
					walkFixtureValue(child)
					continue
				}
				walkFixtureContainer(child)
			}
		case datatypes.JSONMap:
			walkFixtureContainer(map[string]any(typed))
		case []any:
			for _, child := range typed {
				walkFixtureContainer(child)
			}
		}
	}
	for key, value := range refs {
		lowerKey := strings.ToLower(key)
		switch {
		case lowerKey == "fixture_ids", lowerKey == "fixtureids", lowerKey == "fixtures":
			walkFixtureValue(value)
		case strings.Contains(lowerKey, "fixture"):
			walkFixtureValue(value)
		default:
			walkFixtureContainer(value)
		}
	}
	out := make([]uint64, 0, len(ids))
	for id := range ids {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func toUint64(value any) (uint64, bool) {
	switch typed := value.(type) {
	case uint64:
		return typed, typed > 0
	case uint:
		return uint64(typed), typed > 0
	case int:
		return uint64(typed), typed > 0
	case int64:
		return uint64(typed), typed > 0
	case float64:
		if typed > 0 && typed == float64(uint64(typed)) {
			return uint64(typed), true
		}
	case json.Number:
		parsed, err := strconv.ParseUint(string(typed), 10, 64)
		return parsed, err == nil && parsed > 0
	case string:
		parsed, err := strconv.ParseUint(strings.TrimSpace(typed), 10, 64)
		return parsed, err == nil && parsed > 0
	}
	return 0, false
}

func jsonValue(value any) (datatypes.JSON, error) {
	if value == nil {
		return nil, nil
	}
	switch typed := value.(type) {
	case datatypes.JSON:
		return typed, nil
	case json.RawMessage:
		return datatypes.JSON(typed), nil
	case []byte:
		if !json.Valid(typed) {
			return nil, fmt.Errorf("invalid JSON payload")
		}
		return datatypes.JSON(typed), nil
	case string:
		return datatypes.JSON(mustJSONMarshal(typed)), nil
	default:
		bytes, err := json.Marshal(typed)
		if err != nil {
			return nil, err
		}
		return datatypes.JSON(bytes), nil
	}
}

func jsonAny(raw datatypes.JSON) (any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, err
	}
	return value, nil
}

func mustJSONMarshal(value any) []byte {
	bytes, err := json.Marshal(value)
	if err != nil {
		return []byte("null")
	}
	return bytes
}

func expectedString(value any) string {
	raw, err := jsonValue(value)
	if err != nil || len(raw) == 0 {
		return ""
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return string(raw)
	}
	switch typed := decoded.(type) {
	case string:
		return typed
	case float64:
		if typed == float64(int64(typed)) {
			return strconv.FormatInt(int64(typed), 10)
		}
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(typed)
	default:
		bytes, _ := json.Marshal(typed)
		return string(bytes)
	}
}

func mapStringAny(value datatypes.JSONMap) map[string]any {
	if value == nil {
		return nil
	}
	out := make(map[string]any, len(value))
	for key, item := range value {
		out[key] = item
	}
	return out
}

func uint64SliceAny(values []uint64) []any {
	out := make([]any, 0, len(values))
	for _, value := range values {
		out = append(out, value)
	}
	return out
}

func stringMetadata(values map[string]any) map[string]string {
	out := map[string]string{}
	for key, value := range values {
		switch typed := value.(type) {
		case string:
			out[key] = typed
		case fmt.Stringer:
			out[key] = typed.String()
		default:
			bytes, _ := json.Marshal(typed)
			out[key] = string(bytes)
		}
	}
	return out
}

func generatedFixtureObjectKey(kind, name string, now time.Time) string {
	base := strings.ToLower(strings.TrimSpace(name))
	base = strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return '-'
	}, base)
	base = strings.Trim(base, "-_")
	if base == "" {
		base = "fixture"
	}
	return filepath.ToSlash(filepath.Join("fixtures", kind, fmt.Sprintf("%d-%s", now.UnixNano(), base)))
}

func artifactKindForFixture(kind string) domain.ArtifactKind {
	switch kind {
	case FixtureKindImage:
		return domain.ArtifactImage
	case FixtureKindAudio:
		return domain.ArtifactAudio
	case FixtureKindVideo:
		return domain.ArtifactVideo
	default:
		return domain.ArtifactRawRequest
	}
}

func defaultTimeout(timeout int) int {
	if timeout <= 0 {
		return 60000
	}
	return timeout
}

func defaultCostWeight(weight float64) float64 {
	if weight <= 0 {
		return 1
	}
	return weight
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func isMediaCapability(capability domain.Capability) bool {
	switch capability {
	case domain.CapabilityImage, domain.CapabilityAudio, domain.CapabilityVideo, domain.CapabilityAsyncTask:
		return true
	default:
		return false
	}
}

func sortedCapabilities(values map[domain.Capability]struct{}) []domain.Capability {
	out := make([]domain.Capability, 0, len(values))
	for capability := range values {
		out = append(out, capability)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
