export interface paths {
    "/plans": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: {
            parameters: {
                query?: never;
                header?: never;
                path?: never;
                cookie?: never;
            };
            requestBody: {
                content: {
                    "application/json": components["schemas"]["Config"];
                };
            };
            responses: {
                /** @description Frozen plan and digest */
                201: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content?: never;
                };
                /** @description Invalid configuration */
                422: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content?: never;
                };
            };
        };
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/runs": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** @description 不传参数保留完整历史。分页只返回测试指标末值，不含曲线、日志、搜索和森林报告。通过 ids 读取已选曲线，日志按运行单独读取。 */
        get: {
            parameters: {
                query?: {
                    limit?: number;
                    /** @description 上一页的 next_cursor，同一项目内有效 */
                    cursor?: string;
                    /** @description 逗号分隔的运行号，不能和分页参数同时使用 */
                    ids?: string[];
                };
                header?: never;
                path?: never;
                cookie?: never;
            };
            requestBody?: never;
            responses: {
                /** @description 实验列表 */
                200: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content: {
                        "application/json": components["schemas"]["RunPage"];
                    };
                };
                /** @description 分页参数或运行号无效 */
                400: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content?: never;
                };
            };
        };
        put?: never;
        post: {
            parameters: {
                query?: never;
                header?: never;
                path?: never;
                cookie?: never;
            };
            requestBody: {
                content: {
                    "application/json": {
                        plan_id: string;
                        plan_digest: string;
                    };
                };
            };
            responses: {
                /** @description Run accepted */
                202: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content: {
                        "application/json": components["schemas"]["Run"];
                    };
                };
                /** @description Version conflict */
                409: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content?: never;
                };
            };
        };
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/model-drafts": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: {
            parameters: {
                query?: never;
                header?: never;
                path?: never;
                cookie?: never;
            };
            requestBody?: never;
            responses: {
                /** @description Saved configurations */
                200: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content?: never;
                };
            };
        };
        put?: never;
        post: {
            parameters: {
                query?: never;
                header?: never;
                path?: never;
                cookie?: never;
            };
            requestBody: {
                content: {
                    "application/json": components["schemas"]["Config"];
                };
            };
            responses: {
                /** @description Immutable configuration draft */
                201: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content?: never;
                };
            };
        };
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/runs/{id}": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        get: {
            parameters: {
                query?: never;
                header?: never;
                path: {
                    id: components["parameters"]["id"];
                };
                cookie?: never;
            };
            requestBody?: never;
            responses: {
                /** @description Current run and metadata */
                200: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content: {
                        "application/json": components["schemas"]["Run"];
                    };
                };
            };
        };
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/runs/{id}/metrics": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        get: {
            parameters: {
                query?: never;
                header?: never;
                path: {
                    id: components["parameters"]["id"];
                };
                cookie?: never;
            };
            requestBody?: never;
            responses: {
                /** @description Per-series metric history */
                200: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content?: never;
                };
            };
        };
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/runs/{id}/logs": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        get: {
            parameters: {
                query?: never;
                header?: never;
                path: {
                    id: components["parameters"]["id"];
                };
                cookie?: never;
            };
            requestBody?: never;
            responses: {
                /** @description Local execution messages */
                200: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content?: never;
                };
            };
        };
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/searches": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: {
            parameters: {
                query?: never;
                header?: never;
                path?: never;
                cookie?: never;
            };
            requestBody: {
                content: {
                    "application/json": {
                        plan_id: string;
                        plan_digest: string;
                    };
                };
            };
            responses: {
                /** @description Parent run with bounded tuning trials */
                202: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content?: never;
                };
            };
        };
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/searches/{id}/trials": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        get: {
            parameters: {
                query?: never;
                header?: never;
                path: {
                    id: components["parameters"]["id"];
                };
                cookie?: never;
            };
            requestBody?: never;
            responses: {
                /** @description Child runs and validation histories */
                200: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content?: never;
                };
            };
        };
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/comparisons": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: {
            parameters: {
                query?: never;
                header?: never;
                path?: never;
                cookie?: never;
            };
            requestBody: {
                content: {
                    "application/json": {
                        baseline_id: string;
                        candidate_id: string;
                    };
                };
            };
            responses: {
                /** @description Paired evaluation and percentile interval */
                201: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content?: never;
                };
                /** @description Incompatible evaluation cohorts */
                422: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content?: never;
                };
            };
        };
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/runs/{id}/cancel": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: {
            parameters: {
                query?: never;
                header?: never;
                path: {
                    id: components["parameters"]["id"];
                };
                cookie?: never;
            };
            requestBody?: never;
            responses: {
                /** @description Cancelling */
                200: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content?: never;
                };
            };
        };
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/model-versions/{id}/approval": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        get?: never;
        put: {
            parameters: {
                query?: never;
                header?: never;
                path: {
                    id: components["parameters"]["id"];
                };
                cookie?: never;
            };
            requestBody: {
                content: {
                    "application/json": {
                        /** @enum {unknown} */
                        decision: "approved" | "rejected" | "revoked";
                        reason: string;
                        digest: string;
                        revision: number;
                    };
                };
            };
            responses: {
                /** @description Decision bound to model digest */
                200: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content?: never;
                };
            };
        };
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/model-versions/{id}": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        get: {
            parameters: {
                query?: never;
                header?: never;
                path: {
                    id: components["parameters"]["id"];
                };
                cookie?: never;
            };
            requestBody?: never;
            responses: {
                /** @description Model metadata */
                200: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content?: never;
                };
            };
        };
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/model-versions/{id}/compatibility": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: {
            parameters: {
                query?: never;
                header?: never;
                path: {
                    id: components["parameters"]["id"];
                };
                cookie?: never;
            };
            requestBody: components["requestBodies"]["ReplayInput"];
            responses: {
                /** @description Compatible feature signature */
                200: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content?: never;
                };
                /** @description Feature signature mismatch */
                422: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content?: never;
                };
            };
        };
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/model-versions/{id}/replays": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        get: {
            parameters: {
                query?: never;
                header?: never;
                path: {
                    id: components["parameters"]["id"];
                };
                cookie?: never;
            };
            requestBody?: never;
            responses: {
                /** @description Isolated trial history */
                200: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content?: never;
                };
            };
        };
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/model-versions/{id}/replay": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                id: components["parameters"]["id"];
            };
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: {
            parameters: {
                query?: never;
                header?: never;
                path: {
                    id: components["parameters"]["id"];
                };
                cookie?: never;
            };
            requestBody: components["requestBodies"]["ReplayInput"];
            responses: {
                /** @description Frozen-model evaluation or label-free prediction summary. New input never changes the historical test metrics. */
                200: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content: {
                        "application/json": components["schemas"]["Replay"];
                    };
                };
                /** @description Model unavailable or state changed */
                409: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content?: never;
                };
                /** @description Incompatible snapshot or feature definition */
                422: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content?: never;
                };
            };
        };
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/model-versions/{id}/replays/{replay_id}/evaluation": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                id: components["parameters"]["id"];
                replay_id: string;
            };
            cookie?: never;
        };
        /** @description 以原始输入及封存模型还原预测。按主体、物品和事件时间匹配结果快照中的成熟标签，不改写原始测试成绩。 */
        get: {
            parameters: {
                query: {
                    snapshot_id: string;
                };
                header?: never;
                path: {
                    id: components["parameters"]["id"];
                    replay_id: string;
                };
                cookie?: never;
            };
            requestBody?: never;
            responses: {
                /** @description 本次匹配的标签覆盖量和加权指标 */
                200: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content: {
                        "application/json": components["schemas"]["OutcomeEvaluation"];
                    };
                };
                /** @description 模型不可用 */
                409: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content?: never;
                };
                /** @description 业务键冲突、结果快照不兼容或无可匹配的成熟标签 */
                422: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content?: never;
                };
            };
        };
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/model-versions/{id}/replays/{replay_id}/predictions": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                id: components["parameters"]["id"];
                replay_id: string;
            };
            cookie?: never;
        };
        /** @description Recompute at most 50 predictions from an authorized snapshot and approved model. Withdrawn rows are hidden and still count toward the page size. */
        get: {
            parameters: {
                query?: {
                    offset?: number;
                };
                header?: never;
                path: {
                    id: components["parameters"]["id"];
                    replay_id: string;
                };
                cookie?: never;
            };
            requestBody?: never;
            responses: {
                /** @description One page of per-sample probabilities or regression values */
                200: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content: {
                        "application/json": {
                            offset: number;
                            /** @description Total scored rows before withdrawals */
                            rows: number;
                            hidden: number;
                            items: {
                                /** @description One-based sample key before event-time ordering */
                                row: string;
                                /** @description Original business key or sample key when no subject was declared */
                                subject: string;
                                item?: string;
                                /** Format: date-time */
                                time?: string;
                                score: number;
                            }[];
                        };
                    };
                };
                /** @description No snapshot prediction for this model and replay */
                404: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content?: never;
                };
                /** @description Model unapproved or snapshot changed */
                409: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content?: never;
                };
                /** @description Input unavailable or offset out of bounds */
                422: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content?: never;
                };
            };
        };
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
}
export type webhooks = Record<string, never>;
export interface components {
    schemas: {
        OutcomeEvaluation: {
            matched: number;
            rows: number;
            /** Format: date-time */
            as_of: string;
            metrics: {
                [key: string]: number;
            };
        };
        Replay: {
            id: string;
            run_id: string;
            /** @description Empty when applying the training recipe to a raw snapshot */
            feature_version: string;
            feature_name: string;
            /** Format: date-time */
            created_at: string;
            rows: number;
            metrics: {
                [key: string]: number;
            };
            snapshot_id?: string;
            model_digest?: string;
            input_signature?: string;
            excluded?: {
                [key: string]: number;
            };
        };
        RunPage: {
            items: components["schemas"]["Run"][];
            /** Format: date-time */
            as_of: string;
            next_cursor: string;
            summary: boolean;
        };
        Run: {
            id: string;
            name: string;
            version_name: string;
            feature_version: string;
            algorithm: string;
            params: {
                loss: string;
                timeout: number;
            } & {
                [key: string]: unknown;
            };
            task: string;
            state: string;
            feature_name: string;
            snapshot_id: string;
            signature: string;
            digest: string;
            /** Format: date-time */
            created_at: string;
            /** Format: date-time */
            updated_at: string;
            approval: string;
            error: string;
            approved: boolean;
            top_k: number;
            group_limit: number;
            revision: number;
            metrics: {
                [key: string]: number[];
            };
            elapsed_us?: {
                [key: string]: number[];
            };
            logs: string[];
            selected: string[];
            decisions: {
                decision: string;
                reason: string;
                /** Format: date-time */
                at: string;
            }[];
            counts: {
                [key: string]: number;
            };
            cohort: string;
            best_trial?: string;
        };
        /**
         * @example {
         *       "name": "电影",
         *       "version_name": "v1",
         *       "feature_version": "example",
         *       "algorithm": "popular",
         *       "params": {
         *         "top_k": 20,
         *         "group_limit": 5,
         *         "pool": 30,
         *         "timeout": 180
         *       }
         *     }
         * @example {
         *       "name": "评分回归",
         *       "version_name": "v1",
         *       "feature_version": "example",
         *       "algorithm": "forest_regressor",
         *       "params": {
         *         "timeout": 300,
         *         "seed": 42,
         *         "loss": "mse",
         *         "forest": {
         *           "trees": 200,
         *           "depth": 6,
         *           "min_leaf": 2,
         *           "row_fraction": 1,
         *           "max_samples": 4096,
         *           "column_fraction": 0.7,
         *           "bootstrap": true,
         *           "patience": 0,
         *           "permutation": false,
         *           "contamination": 0,
         *           "review_budget": 0
         *         }
         *       }
         *     }
         */
        Config: {
            name: string;
            version_name: string;
            feature_version: string;
            /** @enum {unknown} */
            algorithm: "popular" | "content" | "itemcf" | "hybrid" | "rank_lr" | "rank_fm" | "logistic" | "fm" | "linear" | "variance" | "correlation" | "kmeans" | "forest_classifier" | "forest_regressor" | "isolation_forest";
            params: components["schemas"]["Params"];
        };
        Params: {
            timeout: number;
            top_k?: number;
            group_limit?: number;
            pool?: number;
            routes?: ("popular" | "itemcf" | "content")[];
            forest?: components["schemas"]["ForestOptions"];
            factors?: number;
            clusters?: number;
            epochs?: number;
            learning_rate?: number;
            l2?: number;
            tolerance?: number;
            threshold?: number;
            /** @enum {unknown} */
            loss?: "" | "bce" | "mae" | "mse" | "huber";
            positive_weight?: number;
            negative_ratio?: number;
            seed?: number;
            variance?: number;
            correlation?: number;
            /** @enum {unknown} */
            selector?: "" | "variance" | "correlation";
            huber?: number;
            intercept?: boolean;
            search?: {
                /** @enum {unknown} */
                method: "grid" | "random";
                /** @enum {unknown} */
                metric: "loss" | "auc" | "rmse";
                budget: number;
                seed?: number;
                rates: number[];
                penalties: number[];
            };
        };
        /** @description See trainer-forests.md for algorithm-specific constraints and evaluation conventions. */
        ForestOptions: {
            trees: number;
            depth: number;
            min_leaf: number;
            row_fraction: number;
            max_samples: number;
            column_fraction: number;
            bootstrap?: boolean;
            patience?: number;
            permutation?: boolean;
            contamination?: number;
            review_budget?: number;
        };
        ForestReport: {
            built: number;
            retained: number;
            samples: number;
            columns: number;
            leaves: number;
            cutoff?: number;
            importance?: {
                name: string;
                gain: number;
                permutation?: number;
            }[];
            pr?: {
                threshold: number;
                precision: number;
                recall: number;
            }[];
        };
    };
    responses: never;
    parameters: {
        id: string;
    };
    requestBodies: {
        ReplayInput: {
            content: {
                "application/json": {
                    /** @description Compatible saved version including unlabeled inputs for classification and regression */
                    feature_version?: string;
                    /** @description Apply the original classification or regression recipe without targets to this snapshot */
                    snapshot_id?: string;
                } & (unknown | unknown);
            };
        };
    };
    headers: never;
    pathItems: never;
}
export type $defs = Record<string, never>;
export type operations = Record<string, never>;
