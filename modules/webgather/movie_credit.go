package webgather

const MovieCreditCatalogProvider = "movie_credit_catalog"
const MovieCreditExtractor = "schema_org_movie_credits"
const MovieCreditMaxBodyBytes = 512 * 1024

// MovieCredit describes the named director in a schema.org Movie record.
type MovieCredit struct {
	Title    string `json:"title"`
	Director string `json:"director"`
	URL      string `json:"url"`
}
