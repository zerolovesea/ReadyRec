export interface paths {
    "/v3/session": {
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
                /** @description Local session */
                200: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content: {
                        "application/json": components["schemas"]["Session"];
                    };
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
                        proof: string;
                    };
                };
            };
            responses: {
                /** @description Single-use proof redeemed */
                200: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content?: never;
                };
                /** @description Invalid or expired proof */
                401: {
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
    "/v3/projects": {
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
                /** @description Accessible projects in this personal workspace */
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
            requestBody?: never;
            responses: {
                /** @description New project */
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
    "/v3/capabilities": {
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
                /** @description Registered execution environments */
                200: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content: {
                        "application/json": {
                            cpu: boolean;
                            gpu: boolean;
                            movies: boolean;
                            /** @description Original template gateway */
                            spark: boolean;
                            /** @description Registered Studio graph gateway */
                            spark_graph: boolean;
                        };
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
    "/v3/projects/{project_id}/workflow": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                project_id: string;
            };
            cookie?: never;
        };
        get: {
            parameters: {
                query?: never;
                header?: never;
                path: {
                    project_id: string;
                };
                cookie?: never;
            };
            requestBody?: never;
            responses: {
                /** @description Latest connected lineage for the current project without samples or credentials */
                200: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content: {
                        "application/json": components["schemas"]["Workflow"];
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
    "/v3/projects/{project_id}/activity": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                project_id: string;
            };
            cookie?: never;
        };
        get: {
            parameters: {
                query?: never;
                header?: never;
                path: {
                    project_id: string;
                };
                cookie?: never;
            };
            requestBody?: never;
            responses: {
                /** @description Active local and Spark jobs plus the eight most recently updated tasks in this project */
                200: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content: {
                        "application/json": {
                            items: components["schemas"]["Activity"][];
                        };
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
    "/v3/projects/{project_id}/spark/checks": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                project_id: string;
            };
            cookie?: never;
        };
        get: {
            parameters: {
                query?: never;
                header?: never;
                path: {
                    project_id: string;
                };
                cookie?: never;
            };
            requestBody?: never;
            responses: {
                /** @description Latest 50 project SQL checks, excluding preview data */
                200: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content: {
                        "application/json": {
                            items: {
                                delivery_id: string;
                                sql: string;
                                row_count: number;
                                /** Format: date-time */
                                verified_at: string;
                            }[];
                        };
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
    "/v3/projects/{project_id}/schedules": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                project_id: string;
            };
            cookie?: never;
        };
        get: {
            parameters: {
                query?: never;
                header?: never;
                path: {
                    project_id: string;
                };
                cookie?: never;
            };
            requestBody?: never;
            responses: {
                /** @description Finite training schedules and recent dispatch history */
                200: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content: {
                        "application/json": {
                            items: components["schemas"]["Schedule"][];
                        };
                    };
                };
            };
        };
        put?: never;
        post: {
            parameters: {
                query?: never;
                header?: never;
                path: {
                    project_id: string;
                };
                cookie?: never;
            };
            requestBody: {
                content: {
                    "application/json": components["schemas"]["ScheduleRequest"];
                };
            };
            responses: {
                /** @description A new schedule, without approval or publication authority */
                201: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content: {
                        "application/json": components["schemas"]["Schedule"];
                    };
                };
                /** @description Source run is no longer approved */
                409: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content?: never;
                };
                /** @description Invalid first tick or count */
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
    "/v3/projects/{project_id}/schedules/{id}": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                project_id: string;
                id: string;
            };
            cookie?: never;
        };
        get?: never;
        put: {
            parameters: {
                query?: never;
                header?: never;
                path: {
                    project_id: string;
                    id: string;
                };
                cookie?: never;
            };
            requestBody: {
                content: {
                    "application/json": {
                        revision: number;
                        /** @enum {unknown} */
                        action: "pause" | "resume" | "cancel";
                    };
                };
            };
            responses: {
                /** @description Updated schedule */
                200: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content: {
                        "application/json": components["schemas"]["Schedule"];
                    };
                };
                /** @description Stale revision or invalid source approval */
                409: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content?: never;
                };
                /** @description Invalid action for current state */
                422: {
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
    "/v3/projects/{project_id}/history/{kind}": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                project_id: string;
                kind: "run" | "feature_version" | "release" | "delivery" | "hive_check" | "spark_graph";
            };
            cookie?: never;
        };
        get: {
            parameters: {
                query?: never;
                header?: never;
                path: {
                    project_id: string;
                    kind: "run" | "feature_version" | "release" | "delivery" | "hive_check" | "spark_graph";
                };
                cookie?: never;
            };
            requestBody?: never;
            responses: {
                /** @description Evidence fields in a restored read-only copy */
                200: {
                    headers: {
                        [name: string]: unknown;
                    };
                    content?: never;
                };
                /** @description Not a historical workspace or unknown kind */
                404: {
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
        WorkflowItem: {
            id: string;
            name: string;
            state?: string;
            engine?: string;
            kind?: string;
            size?: number;
            unlinked?: number;
            rows?: number;
            hive?: boolean;
            approved?: boolean;
            online?: boolean;
            /** @description A committed file receipt exists for this active release and its current routing generation. */
            delivered?: boolean;
        };
        Workflow: {
            data?: components["schemas"]["WorkflowItem"];
            features?: components["schemas"]["WorkflowItem"];
            model?: components["schemas"]["WorkflowItem"];
            release?: components["schemas"]["WorkflowItem"];
        };
        Activity: {
            id: string;
            /** @enum {unknown} */
            engine: "local" | "spark";
            name: string;
            version: string;
            algorithm: string;
            state: string;
            active: boolean;
            snapshot?: boolean;
            /** Format: date-time */
            updated_at: string;
            step: number;
            /** @description Zero when no denominator has been reported */
            total: number;
            unit?: string;
            series: {
                [key: string]: number[];
            };
        };
        ScheduleRequest: {
            source_id: string;
            digest: string;
            /** Format: date-time */
            next_at: string;
            /** @enum {unknown} */
            period: "once" | "daily" | "weekly";
            remaining: number;
            latest_matching: boolean;
        };
        Schedule: {
            id: string;
            source_id: string;
            digest: string;
            model: string;
            feature: string;
            /** Format: date-time */
            next_at: string;
            /** @enum {unknown} */
            period: "once" | "daily" | "weekly";
            remaining: number;
            latest_matching: boolean;
            /** @enum {unknown} */
            state: "armed" | "paused" | "done" | "cancelled";
            revision: number;
            history: {
                /** Format: date-time */
                at: string;
                run_id?: string;
                /** @enum {unknown} */
                state: "submitted" | "failed" | "skipped";
                message?: string;
            }[];
        };
        Session: {
            csrf: string;
            history_only?: boolean;
            principal: string;
            /** @enum {string} */
            mode: "personal";
        };
        Project: {
            id: string;
            name: string;
            /** Format: date-time */
            created_at: string;
        };
        Flow: {
            /** @enum {string} */
            kind: "data" | "model" | "release";
            nodes: {
                id: string;
                kind: string;
                params?: Record<string, never>;
            }[];
            edges: {
                source: string;
                target: string;
            }[];
        };
        Manifest: {
            id: string;
            sha256: string;
            rows: number;
        };
    };
    responses: never;
    parameters: never;
    requestBodies: never;
    headers: never;
    pathItems: never;
}
export type $defs = Record<string, never>;
export type operations = Record<string, never>;
