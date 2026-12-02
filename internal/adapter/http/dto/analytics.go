package dto

import "github.com/benkivuva/storefront-backend/internal/domain"

// Analytics responses are aliases of the domain result types so the JSON
// envelope, cache encoding, and API contract cannot drift apart.
type SalesAnalyticsResponse = domain.SalesResult
type TopCustomersResponse = domain.TopCustomersResult
type TopProductsResponse = domain.TopProductsResult
