package crawls

import (
	"context"
	"net/http"
	"sort"
	"strings"

	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/db"
	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
)

type heuristicOutcomes struct {
	ATSFound           int `json:"ats_found"`
	NonATSCareersFound int `json:"non_ats_careers_found"`
	JSShell            int `json:"js_shell"`
	NotFound           int `json:"not_found"`
	TerminalFailure    int `json:"terminal_failure"`
}

type heuristicVendorCount struct {
	Vendor           string `json:"vendor"`
	Count            int    `json:"count"`
	CareersPageFound int    `json:"careers_page_found"`
	OtherOutcomes    int    `json:"other_outcomes"`
}

type heuristicSupportedATS struct {
	Vendor string `json:"vendor"`
	Count  int    `json:"count"`
}

type heuristicCareersSummaryResponse struct {
	TrackedCompanies      int                     `json:"tracked_companies"`
	VendorHintedCompanies int                     `json:"vendor_hinted_companies"`
	Outcomes              heuristicOutcomes       `json:"outcomes"`
	TopMissingVendors     []heuristicVendorCount  `json:"top_missing_vendors"`
	SupportedATS          []heuristicSupportedATS `json:"supported_ats"`
}

type heuristicFacetDocument struct {
	Outcomes []struct {
		ID    string `bson:"_id"`
		Count int    `bson:"count"`
	} `bson:"outcomes"`
	Vendors []struct {
		ID struct {
			Vendor string `bson:"vendor"`
			Status string `bson:"status"`
		} `bson:"_id"`
		Count int `bson:"count"`
	} `bson:"vendors"`
	Terminal []struct {
		Count int `bson:"count"`
	} `bson:"terminal"`
}

func GetAdminHeuristicCareersSummary(c *gin.Context) {
	companies := getMongoClient().Database(db.GetDatabaseName("companies", "")).Collection("companies")
	pipeline := bson.A{
		bson.D{{Key: "$facet", Value: bson.D{
			{Key: "outcomes", Value: bson.A{
				bson.D{{Key: "$match", Value: bson.D{{Key: "heuristic_careers_enrichment.status", Value: bson.D{{Key: "$exists", Value: true}}}}}},
				bson.D{{Key: "$group", Value: bson.D{{Key: "_id", Value: "$heuristic_careers_enrichment.status"}, {Key: "count", Value: bson.D{{Key: "$sum", Value: 1}}}}}},
			}},
			{Key: "vendors", Value: bson.A{
				bson.D{{Key: "$match", Value: bson.D{{Key: "heuristic_careers_enrichment.detected_vendor", Value: bson.D{{Key: "$nin", Value: bson.A{"", nil}}}}}}},
				bson.D{{Key: "$group", Value: bson.D{{Key: "_id", Value: bson.D{{Key: "vendor", Value: "$heuristic_careers_enrichment.detected_vendor"}, {Key: "status", Value: "$heuristic_careers_enrichment.status"}}}, {Key: "count", Value: bson.D{{Key: "$sum", Value: 1}}}}}},
			}},
			{Key: "terminal", Value: bson.A{
				bson.D{{Key: "$match", Value: bson.D{{Key: "enrichment_ats_enrichment_terminal_failure", Value: bson.D{{Key: "$exists", Value: true}}}}}},
				bson.D{{Key: "$count", Value: "count"}},
			}},
		}}},
	}

	cursor, err := companies.Aggregate(context.Background(), pipeline)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to load heuristic careers summary"})
		return
	}
	defer cursor.Close(context.Background())

	var facet heuristicFacetDocument
	if cursor.Next(context.Background()) {
		if err := cursor.Decode(&facet); err != nil && err != mongo.ErrNoDocuments {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to load heuristic careers summary"})
			return
		}
	}

	outcomesByStatus := map[string]int{}
	for _, row := range facet.Outcomes {
		outcomesByStatus[strings.TrimSpace(row.ID)] = row.Count
	}
	outcomes := heuristicOutcomes{
		ATSFound:           outcomesByStatus["ats_found"],
		NonATSCareersFound: outcomesByStatus["non_ats_careers_found"],
		JSShell:            outcomesByStatus["js_shell"],
		NotFound:           outcomesByStatus["not_found"],
	}
	tracked := outcomes.ATSFound + outcomes.NonATSCareersFound + outcomes.JSShell + outcomes.NotFound
	if len(facet.Terminal) > 0 {
		outcomes.TerminalFailure = facet.Terminal[0].Count
	}

	supportedVendors := map[string]bool{"greenhouse": true, "lever": true, "ashby": true}
	missingByVendor := map[string]*heuristicVendorCount{}
	supportedCounts := map[string]int{}
	vendorHinted := 0
	for _, row := range facet.Vendors {
		vendor := strings.ToLower(strings.TrimSpace(row.ID.Vendor))
		if vendor == "" || row.Count <= 0 {
			continue
		}
		vendorHinted += row.Count
		if supportedVendors[vendor] {
			supportedCounts[vendor] += row.Count
			continue
		}
		entry := missingByVendor[vendor]
		if entry == nil {
			entry = &heuristicVendorCount{Vendor: vendor}
			missingByVendor[vendor] = entry
		}
		entry.Count += row.Count
		if strings.TrimSpace(row.ID.Status) == "non_ats_careers_found" {
			entry.CareersPageFound += row.Count
		} else {
			entry.OtherOutcomes += row.Count
		}
	}

	missing := make([]heuristicVendorCount, 0, len(missingByVendor))
	for _, entry := range missingByVendor {
		missing = append(missing, *entry)
	}
	sort.SliceStable(missing, func(i, j int) bool {
		if missing[i].Count != missing[j].Count {
			return missing[i].Count > missing[j].Count
		}
		return missing[i].Vendor < missing[j].Vendor
	})
	if len(missing) > 10 {
		missing = missing[:10]
	}

	supported := make([]heuristicSupportedATS, 0, len(supportedCounts))
	for _, vendor := range []string{"greenhouse", "lever", "ashby"} {
		if count := supportedCounts[vendor]; count > 0 {
			supported = append(supported, heuristicSupportedATS{Vendor: vendor, Count: count})
		}
	}

	c.JSON(http.StatusOK, heuristicCareersSummaryResponse{
		TrackedCompanies:      tracked,
		VendorHintedCompanies: vendorHinted,
		Outcomes:              outcomes,
		TopMissingVendors:     missing,
		SupportedATS:          supported,
	})
}
