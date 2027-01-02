package crawls

import (
	"context"
	"net/http"
	"sort"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/db"
	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/bson"
)

const (
	companiesCollectionName  = "companies"
	jobsCollectionName       = "job-descriptions"
	zeroJobATSCompaniesLimit = 10
)

type jobDiscoveryLiveInventory struct {
	OpenJobs              int `json:"open_jobs"`
	ClosedJobs            int `json:"closed_jobs"`
	NewJobs24h            int `json:"new_jobs_24h"`
	NewJobs7d             int `json:"new_jobs_7d"`
	CompaniesWithOpenJobs int `json:"companies_with_open_jobs"`
}

type jobDiscoveryFunnel struct {
	TrackedCompanies         int `json:"tracked_companies"`
	ATSResolvedCompanies     int `json:"ats_resolved_companies"`
	ATSCompaniesWithOpenJobs int `json:"ats_companies_with_open_jobs"`
	OpenJobs                 int `json:"open_jobs"`
}

type jobDiscoveryPlatformCount struct {
	Platform string `json:"platform"`
	OpenJobs int    `json:"open_jobs"`
}

type jobDiscoveryOperations struct {
	NeverCheckedCompanies       int `json:"never_checked_companies"`
	DueRetryCompanies           int `json:"due_retry_companies"`
	ATSCompaniesWithoutOpenJobs int `json:"ats_companies_without_open_jobs"`
}

type zeroJobATSCompany struct {
	Name        string `json:"name"`
	ATSProvider string `json:"ats_provider"`
	ATSSlug     string `json:"ats_slug"`
}

type jobDiscoverySummaryResponse struct {
	GeneratedAt         string                      `json:"generated_at"`
	LiveInventory       jobDiscoveryLiveInventory   `json:"live_inventory"`
	Funnel              jobDiscoveryFunnel          `json:"funnel"`
	Platforms           []jobDiscoveryPlatformCount `json:"platforms"`
	Operations          jobDiscoveryOperations      `json:"operations"`
	ZeroJobATSCompanies []zeroJobATSCompany         `json:"zero_job_ats_companies"`
}

type jobDiscoveryCountRow struct {
	Count int `bson:"count"`
}

type jobDiscoveryATSCompany struct {
	CompanyID   string `bson:"company_id"`
	Name        string `bson:"name"`
	ATSProvider string `bson:"ats_provider"`
	ATSSlug     string `bson:"ats_slug"`
}

type jobDiscoveryCompanyFacet struct {
	Heuristic    []jobDiscoveryCountRow   `bson:"heuristic"`
	NeverChecked []jobDiscoveryCountRow   `bson:"never_checked"`
	DueRetry     []jobDiscoveryCountRow   `bson:"due_retry"`
	ATSCompanies []jobDiscoveryATSCompany `bson:"ats_companies"`
}

type jobDiscoveryJobFacet struct {
	Inventory []struct {
		OpenJobs   int `bson:"open_jobs"`
		ClosedJobs int `bson:"closed_jobs"`
		NewJobs24h int `bson:"new_jobs_24h"`
		NewJobs7d  int `bson:"new_jobs_7d"`
	} `bson:"inventory"`
	OpenCompanyIDs []struct {
		CompanyID string `bson:"company_id"`
	} `bson:"open_company_ids"`
	Platforms []struct {
		Platform string `bson:"platform"`
		OpenJobs int    `bson:"open_jobs"`
	} `bson:"platforms"`
}

func GetAdminJobDiscoverySummary(c *gin.Context) {
	now := time.Now().UTC()
	client := getMongoClient()
	ctx := context.Background()

	companiesCollection := client.Database(db.GetDatabaseName(companiesCollectionName, "")).Collection(companiesCollectionName)
	companyFacet, err := loadJobDiscoveryCompanyFacet(ctx, companiesCollection, now)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to load job discovery summary"})
		return
	}

	jobsCollection := client.Database(db.GetDatabaseName(jobsCollectionName, "")).Collection(jobsCollectionName)
	jobFacet, err := loadJobDiscoveryJobFacet(ctx, jobsCollection, now)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to load job discovery summary"})
		return
	}

	summary := buildJobDiscoverySummary(now, companyFacet, jobFacet)
	c.JSON(http.StatusOK, summary)
}

func loadJobDiscoveryCompanyFacet(ctx context.Context, collection MongoCollectionIface, now time.Time) (jobDiscoveryCompanyFacet, error) {
	var facet jobDiscoveryCompanyFacet
	cursor, err := collection.Aggregate(ctx, jobDiscoveryCompanyPipeline(now))
	if err != nil {
		return facet, err
	}
	defer cursor.Close(ctx)
	if cursor.Next(ctx) {
		if err := cursor.Decode(&facet); err != nil {
			return facet, err
		}
	}
	return facet, nil
}

func loadJobDiscoveryJobFacet(ctx context.Context, collection MongoCollectionIface, now time.Time) (jobDiscoveryJobFacet, error) {
	var facet jobDiscoveryJobFacet
	cursor, err := collection.Aggregate(ctx, jobDiscoveryJobsPipeline(now))
	if err != nil {
		return facet, err
	}
	defer cursor.Close(ctx)
	if cursor.Next(ctx) {
		if err := cursor.Decode(&facet); err != nil {
			return facet, err
		}
	}
	return facet, nil
}

func jobDiscoveryCompanyPipeline(now time.Time) bson.A {
	trackedStatuses := bson.A{"ats_found", "non_ats_careers_found", "js_shell", "not_found"}
	atsResolvedMatch := bson.D{
		{Key: "ats_provider", Value: bson.D{{Key: "$exists", Value: true}, {Key: "$nin", Value: bson.A{"", nil}}}},
		{Key: "ats_slug", Value: bson.D{{Key: "$exists", Value: true}, {Key: "$nin", Value: bson.A{"", nil}}}},
	}
	neverCheckedMatch := bson.D{{Key: "$or", Value: bson.A{
		bson.D{{Key: "heuristic_careers_enrichment.status", Value: bson.D{{Key: "$exists", Value: false}}}},
		bson.D{{Key: "heuristic_careers_enrichment.status", Value: ""}},
	}}}
	dueRetryMatch := bson.D{{Key: "heuristic_careers_enrichment.next_retry_at", Value: bson.D{
		{Key: "$ne", Value: nil},
		{Key: "$lte", Value: now},
	}}}

	return bson.A{bson.D{{Key: "$facet", Value: bson.D{
		{Key: "heuristic", Value: bson.A{
			bson.D{{Key: "$match", Value: bson.D{{Key: "heuristic_careers_enrichment.status", Value: bson.D{{Key: "$in", Value: trackedStatuses}}}}}},
			bson.D{{Key: "$count", Value: "count"}},
		}},
		{Key: "never_checked", Value: bson.A{
			bson.D{{Key: "$match", Value: neverCheckedMatch}},
			bson.D{{Key: "$count", Value: "count"}},
		}},
		{Key: "due_retry", Value: bson.A{
			bson.D{{Key: "$match", Value: dueRetryMatch}},
			bson.D{{Key: "$count", Value: "count"}},
		}},
		{Key: "ats_companies", Value: bson.A{
			bson.D{{Key: "$match", Value: atsResolvedMatch}},
			bson.D{{Key: "$project", Value: bson.D{
				{Key: "_id", Value: 0},
				{Key: "company_id", Value: bson.D{{Key: "$convert", Value: bson.D{
					{Key: "input", Value: "$_id"},
					{Key: "to", Value: "string"},
					{Key: "onError", Value: ""},
				}}}},
				{Key: "name", Value: 1},
				{Key: "ats_provider", Value: 1},
				{Key: "ats_slug", Value: 1},
			}}},
		}},
	}}}}
}

func jobDiscoveryJobsPipeline(now time.Time) bson.A {
	cutoff24h := now.Add(-24 * time.Hour).Unix()
	cutoff7d := now.Add(-7 * 24 * time.Hour).Unix()
	openMatch := bson.D{{Key: "is_open", Value: bson.D{{Key: "$ne", Value: false}}}}

	return bson.A{bson.D{{Key: "$facet", Value: bson.D{
		{Key: "inventory", Value: bson.A{
			bson.D{{Key: "$group", Value: bson.D{
				{Key: "_id", Value: nil},
				{Key: "open_jobs", Value: bson.D{{Key: "$sum", Value: bson.D{{Key: "$cond", Value: bson.A{
					bson.D{{Key: "$ne", Value: bson.A{"$is_open", false}}},
					1,
					0,
				}}}}}},
				{Key: "closed_jobs", Value: bson.D{{Key: "$sum", Value: bson.D{{Key: "$cond", Value: bson.A{
					bson.D{{Key: "$eq", Value: bson.A{"$is_open", false}}},
					1,
					0,
				}}}}}},
				{Key: "new_jobs_24h", Value: bson.D{{Key: "$sum", Value: bson.D{{Key: "$cond", Value: bson.A{
					bson.D{{Key: "$gte", Value: bson.A{
						bson.D{{Key: "$ifNull", Value: bson.A{"$created_at.seconds", 0}}},
						cutoff24h,
					}}},
					1,
					0,
				}}}}}},
				{Key: "new_jobs_7d", Value: bson.D{{Key: "$sum", Value: bson.D{{Key: "$cond", Value: bson.A{
					bson.D{{Key: "$gte", Value: bson.A{
						bson.D{{Key: "$ifNull", Value: bson.A{"$created_at.seconds", 0}}},
						cutoff7d,
					}}},
					1,
					0,
				}}}}}},
			}}},
		}},
		{Key: "open_company_ids", Value: bson.A{
			bson.D{{Key: "$match", Value: openMatch}},
			bson.D{{Key: "$project", Value: bson.D{
				{Key: "_id", Value: 0},
				{Key: "company_ref", Value: bson.D{{Key: "$convert", Value: bson.D{
					{Key: "input", Value: bson.D{{Key: "$ifNull", Value: bson.A{"$company", ""}}}},
					{Key: "to", Value: "string"},
					{Key: "onError", Value: ""},
				}}}},
			}}},
			bson.D{{Key: "$match", Value: bson.D{{Key: "company_ref", Value: bson.D{{Key: "$ne", Value: ""}}}}}},
			bson.D{{Key: "$group", Value: bson.D{{Key: "_id", Value: "$company_ref"}}}},
			bson.D{{Key: "$project", Value: bson.D{
				{Key: "_id", Value: 0},
				{Key: "company_id", Value: "$_id"},
			}}},
		}},
		{Key: "platforms", Value: bson.A{
			bson.D{{Key: "$match", Value: openMatch}},
			bson.D{{Key: "$group", Value: bson.D{
				{Key: "_id", Value: bson.D{{Key: "$ifNull", Value: bson.A{"$platform", "unknown"}}}},
				{Key: "open_jobs", Value: bson.D{{Key: "$sum", Value: 1}}},
			}}},
			bson.D{{Key: "$project", Value: bson.D{
				{Key: "_id", Value: 0},
				{Key: "platform", Value: "$_id"},
				{Key: "open_jobs", Value: 1},
			}}},
			bson.D{{Key: "$sort", Value: bson.D{{Key: "open_jobs", Value: -1}, {Key: "platform", Value: 1}}}},
		}},
	}}}}
}

func buildJobDiscoverySummary(now time.Time, companyFacet jobDiscoveryCompanyFacet, jobFacet jobDiscoveryJobFacet) jobDiscoverySummaryResponse {
	firstCount := func(rows []jobDiscoveryCountRow) int {
		if len(rows) == 0 {
			return 0
		}
		return rows[0].Count
	}

	openJobs := 0
	closedJobs := 0
	newJobs24h := 0
	newJobs7d := 0
	if len(jobFacet.Inventory) > 0 {
		inventory := jobFacet.Inventory[0]
		openJobs = inventory.OpenJobs
		closedJobs = inventory.ClosedJobs
		newJobs24h = inventory.NewJobs24h
		newJobs7d = inventory.NewJobs7d
	}
	openCompanyIDs := make(map[string]struct{}, len(jobFacet.OpenCompanyIDs))
	for _, row := range jobFacet.OpenCompanyIDs {
		if row.CompanyID == "" {
			continue
		}
		openCompanyIDs[row.CompanyID] = struct{}{}
	}
	companiesWithOpenJobs := len(openCompanyIDs)
	atsResolved := len(companyFacet.ATSCompanies)

	platforms := make([]jobDiscoveryPlatformCount, 0, len(jobFacet.Platforms))
	for _, row := range jobFacet.Platforms {
		platforms = append(platforms, jobDiscoveryPlatformCount{Platform: row.Platform, OpenJobs: row.OpenJobs})
	}

	zeroJobATSCompanies := make([]zeroJobATSCompany, 0)
	atsCompaniesWithOpenJobs := 0
	for _, company := range companyFacet.ATSCompanies {
		if _, hasOpenJobs := openCompanyIDs[company.CompanyID]; hasOpenJobs {
			atsCompaniesWithOpenJobs++
			continue
		}
		zeroJobATSCompanies = append(zeroJobATSCompanies, zeroJobATSCompany{
			Name:        company.Name,
			ATSProvider: company.ATSProvider,
			ATSSlug:     company.ATSSlug,
		})
	}
	sort.SliceStable(zeroJobATSCompanies, func(i, j int) bool {
		if zeroJobATSCompanies[i].Name != zeroJobATSCompanies[j].Name {
			return zeroJobATSCompanies[i].Name < zeroJobATSCompanies[j].Name
		}
		if zeroJobATSCompanies[i].ATSProvider != zeroJobATSCompanies[j].ATSProvider {
			return zeroJobATSCompanies[i].ATSProvider < zeroJobATSCompanies[j].ATSProvider
		}
		return zeroJobATSCompanies[i].ATSSlug < zeroJobATSCompanies[j].ATSSlug
	})
	zeroJobATS := len(zeroJobATSCompanies)
	if len(zeroJobATSCompanies) > zeroJobATSCompaniesLimit {
		zeroJobATSCompanies = zeroJobATSCompanies[:zeroJobATSCompaniesLimit]
	}

	return jobDiscoverySummaryResponse{
		GeneratedAt: now.Format(time.RFC3339),
		LiveInventory: jobDiscoveryLiveInventory{
			OpenJobs:              openJobs,
			ClosedJobs:            closedJobs,
			NewJobs24h:            newJobs24h,
			NewJobs7d:             newJobs7d,
			CompaniesWithOpenJobs: companiesWithOpenJobs,
		},
		Funnel: jobDiscoveryFunnel{
			TrackedCompanies:         firstCount(companyFacet.Heuristic),
			ATSResolvedCompanies:     atsResolved,
			ATSCompaniesWithOpenJobs: atsCompaniesWithOpenJobs,
			OpenJobs:                 openJobs,
		},
		Platforms: platforms,
		Operations: jobDiscoveryOperations{
			NeverCheckedCompanies:       firstCount(companyFacet.NeverChecked),
			DueRetryCompanies:           firstCount(companyFacet.DueRetry),
			ATSCompaniesWithoutOpenJobs: zeroJobATS,
		},
		ZeroJobATSCompanies: zeroJobATSCompanies,
	}
}
