import type { components } from "@tallpine/shared/api/schema";

// Review calls live in @tallpine/shared/client/reviews (send them through
// apiClient(cfg)); these are the wire types mobile screens name.

export type ReviewRun = components["schemas"]["ReviewRun"];

export type PRReviewState = components["schemas"]["PRReviewState"];

export type ReviewerSurface = components["schemas"]["DomainReviewerSurface"];

export type { ReviewsResponse as SessionReviews } from "@tallpine/shared/client/reviews";

export type ReviewerAgentConfig = components["schemas"]["AgentConfig"];
