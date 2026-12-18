package v1alpha1

// ResourceAPITokens is the name by which RBAC rules refer to Kargo API
// tokens. It belongs to the Kargo API group. Kubernetes serves no resource by
// this name: it exists only in RBAC rules and in the permissions the Kargo API
// server asks for before it handles the Secret that holds a token.
const ResourceAPITokens = "apitokens"
