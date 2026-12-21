export interface paths {
    "/hive": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["getHiveCapabilities"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/hive/catalog": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["browseHive"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/hive/preview": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["previewHive"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/hive/import": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["freezeHive"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/connections": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["listGrants"];
        put?: never;
        post: operations["loadMovieLens"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/connections/test": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /** @description Read column names only. Submit one text part named input containing JSON, with a 128 KiB limit on the entire form. */
        post: operations["testPersonalConnection"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/connections/read": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * @description Submit one text part named input containing JSON, up to 128 KiB for the entire form.
         *     Resend the tested connection and probe with explicit consent to copy the selected columns locally.
         *     Reads are limited to 10,000 rows and 10 MiB. Connection credentials are transient.
         */
        post: operations["readPersonalConnection"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/cloud/plan": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * @description Submit separate text fields in a form up to 48 KiB. The signed URL or OAuth token is used for this read only.
         *     The local copy is limited to 10 MiB, 100,000 rows, 64 columns and 1,800,000 cells.
         */
        post: operations["planCloudImport"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/snapshots/plan": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["importRegisteredProjection"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/flows/{flow_id}/draft": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                flow_id: string;
            };
            cookie?: never;
        };
        get: operations["getGraphDraft"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch: operations["updateGraphDraft"];
        trace?: never;
    };
    "/uploads": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["prepareUpload"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/uploads/{upload_id}/parts/{part}": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                upload_id: string;
                part: number;
            };
            cookie?: never;
        };
        get?: never;
        put: operations["uploadPart"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/uploads/{upload_id}/complete": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                upload_id: string;
            };
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["completeUpload"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/snapshots": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["listSnapshots"];
        put?: never;
        post: operations["confirmUpload"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/snapshots/compose": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /**
         * @description Reuse sealed tables from this project in the given order. The first table is the base and joins start empty.
         *     Table names must be unique ignoring case. Check grants and digests again before publishing.
         *     Local tables share a 1,800,000-cell budget. A Hive selection must contain all tables
         *     of one Hive snapshot in their original order, with no local tables.
         */
        post: operations["composeSnapshot"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/previews": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["previewJoin"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/flows": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["sealJoin"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/feature-previews": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["previewFeatures"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/feature-versions": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["listFeatureVersions"];
        put?: never;
        post: operations["sealFeatures"];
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
        ImportError: {
            code: string;
            message: string;
            trace_id: string;
            issues: unknown[];
            retryable: boolean;
        };
        PersonalConnection: {
            /** @enum {string} */
            driver: "mysql" | "postgres" | "duckdb" | "clickhouse" | "flink";
            /** @enum {string} */
            provider?: "" | "google" | "tencent" | "aliyun";
            /** @description Hostname or IP address without a port */
            host?: string;
            port?: number;
            database: string;
            /** @description Schema for PostgreSQL and DuckDB or catalog for Flink */
            schema?: string;
            relation: string;
            username?: string;
            /** @description Up to 4096 bytes */
            password?: string;
            /** @description Optional local OpenSSH alias */
            ssh?: string;
            /** @description Required for managed databases and non-local hosts */
            tls?: boolean;
            /** @description Optional public CA certificate in PEM format up to 64 KiB */
            ca?: string;
        } & ({
            /** @constant */
            driver: "postgres";
            /** @description Hostname or IP address without a port */
            host: string;
            port: number;
            username: string;
            password: string;
            schema: string;
        } | {
            /** @constant */
            driver: "mysql";
            /** @description Hostname or IP address without a port */
            host: string;
            port: number;
            username: string;
            password: string;
            /** @constant */
            schema?: "";
        } | {
            /** @constant */
            driver: "duckdb";
            schema: string;
            database?: string;
            /** @constant */
            provider?: "";
            /** @constant */
            ssh?: "";
            /** @constant */
            tls?: false;
        } | {
            /** @constant */
            driver: "flink";
            /** @description Hostname or IP address without a port */
            host: string;
            port: number;
            schema: string;
            database?: string;
            /** @constant */
            provider?: "";
            /** @constant */
            ssh?: "";
        } | {
            /** @constant */
            driver: "clickhouse";
            /** @description Hostname or IP address without a port */
            host: string;
            port: number;
            username: string;
            database?: string;
            /** @constant */
            provider?: "";
            /** @constant */
            ssh?: "";
            /** @constant */
            schema?: "";
        });
        ConnectionTest: {
            connection: components["schemas"]["PersonalConnection"];
        };
        ConnectionProbe: {
            columns: string[];
            /**
             * Format: int64
             * @description Expiration in Unix seconds
             */
            expires: number;
            proof: string;
        };
        ConnectionRead: {
            connection: components["schemas"]["PersonalConnection"];
            probe: components["schemas"]["ConnectionProbe"];
            /** @description Chosen subset of the tested columns */
            columns: string[];
            table: string;
            parent_id?: string;
            /**
             * @description Start with one table and no joins. Use parent_id only to check the current snapshot at confirmation.
             * @default false
             */
            independent: boolean;
            /** @constant */
            authorized: true;
        };
        CloudImport: {
            table: string;
            parent_id?: string;
            /**
             * @description Set to 'true' to start with one table and no joins. Check parent_id only at confirmation.
             * @default false
             * @enum {string}
             */
            independent: "true" | "false";
            /** @description BigQuery project.dataset.table */
            remote?: string;
            /** @description BigQuery scalar field names separated by commas or whitespace. Empty selects all. Output follows source order. */
            columns?: string;
        } & ({
            /** @constant */
            kind: "object";
            /** @description Direct OSS, COS, GCS or S3 HTTPS URL for a CSV, TSV or tab-delimited TXT file. Redirects are rejected. */
            credential: string;
        } | {
            /** @constant */
            kind: "warehouse";
            remote: string;
            /** @description OAuth access token for reading a native BigQuery table and its schema */
            credential: string;
        });
        /**
         * @description Source identifier for display. Connection settings and credentials are excluded.
         * @enum {string}
         */
        ImportOrigin: "mysql" | "postgres" | "duckdb" | "clickhouse" | "flink" | "google" | "tencent" | "aliyun" | "s3" | "gcs" | "oss" | "cos" | "warehouse";
        WorkbookChoice: {
            sha256: string;
            sheets: string[];
        };
        UploadDeclaration: {
            upload_id: string;
            missing: number[];
        };
        HiveAccess: {
            enabled: boolean;
            reason: string;
            cluster: string;
            /** @constant */
            queue: "default";
            max_rows: number;
            max_bytes: number;
        };
        HiveList: {
            items: string[];
            truncated: boolean;
        };
        HivePartition: {
            [key: string]: string;
        };
        HiveTable: {
            columns: {
                name: string;
                type: string;
                partition: boolean;
                selectable: boolean;
            }[];
            partitions: components["schemas"]["HivePartition"][];
            truncated: boolean;
        };
        HiveProjection: {
            database: string;
            table: string;
            partition: components["schemas"]["HivePartition"];
            columns: string[];
        };
        HiveInput: components["schemas"]["HiveProjection"] & {
            name: string;
        };
        HiveSample: {
            columns: string[];
            rows: string[][];
            bytes: number;
            truncated: boolean;
        };
        Table: {
            name: string;
            rows: number;
            columns: string[];
            kinds: string[];
            source: string;
            origin?: components["schemas"]["ImportOrigin"];
            /** @description Original registry binding of a sealed projection. Hive grants and paths remain private. */
            readonly grant?: {
                source_id: string;
                relation: string;
                batch_id: string;
                grant_digest: string;
            };
            hive?: {
                database: string;
                table: string;
                partition: components["schemas"]["HivePartition"];
                digest: string;
            };
            sheet?: string;
            digest: string;
        };
        Snapshot: {
            id: string;
            name: string;
            parent_id: string;
            base: string;
            tables: components["schemas"]["Table"][];
            joins: components["schemas"]["Flow"]["joins"];
        };
        FeatureVersion: {
            id: string;
            name: string;
            signature: string;
            snapshot_id: string;
            label_kind: string;
            columns: string[];
            recommendation: boolean;
            hive?: boolean;
            rows: number;
            recipe: components["schemas"]["Recipe"];
        };
        UpdatePlan: {
            plan_id: string;
            digest: string;
            mode: string;
            key: string;
            second_key?: string;
            table: string;
            original: string;
            origin?: components["schemas"]["ImportOrigin"];
            sheet?: string;
            snapshot: components["schemas"]["Snapshot"];
            affected: string[] | null;
            delta: {
                inserted: number;
                changed: number;
                removed: number;
                kept: number;
                new_columns: string[] | null;
                dropped: string[] | null;
                omitted?: string[] | null;
            };
        };
        Stats: {
            name: string;
            missing: number;
            distinct: number;
            numeric: boolean;
            min: number;
            mean: number;
            p50: number;
            p95: number;
            max: number;
        };
        Preview: {
            columns: string[];
            rows: string[][];
            total: number;
            stats: components["schemas"]["Stats"][];
            checks: {
                input: number;
                matched: number;
                null_keys: number;
                left_duplicates: number;
                right_null_keys: number;
                output: number;
            }[];
        };
        FeatureSummary: {
            stats: components["schemas"]["Stats"][];
            columns: string[];
            values: number[][];
            counts: {
                [key: string]: number;
            };
            excluded?: {
                [key: string]: number;
            };
            sql_plans?: {
                name: string;
                /** @constant */
                dialect: "scalar-v1";
                rows: number;
                tree_size: number;
            }[];
            cutoffs?: {
                [key: string]: string;
            };
            positive: number;
            rows: number;
            recommendation: boolean;
        };
        /**
         * @example {
         *       "snapshot_id": "snap_demo",
         *       "base": "ratings",
         *       "joins": [
         *         {
         *           "left": "ratings",
         *           "right": "movies",
         *           "key": "movie_id",
         *           "foreign": "movie_id",
         *           "kind": "left"
         *         }
         *       ]
         *     }
         */
        Flow: {
            snapshot_id: string;
            base: string;
            joins: {
                left: string;
                right: string;
                key: string;
                foreign: string;
                /** @enum {string} */
                kind: "left" | "inner";
            }[];
        };
        /**
         * @example {
         *       "name": "recent",
         *       "snapshot_id": "snap_demo",
         *       "label_kind": "binary",
         *       "label": "rating",
         *       "threshold": 4,
         *       "user": "user_id",
         *       "time": "timestamp",
         *       "nodes": [
         *         {
         *           "name": "actions_7d",
         *           "op": "count",
         *           "days": 7
         *         }
         *       ]
         *     }
         * @example {
         *       "name": "scaled",
         *       "snapshot_id": "snap_demo",
         *       "label_kind": "binary",
         *       "label": "rating",
         *       "threshold": 4,
         *       "user": "user_id",
         *       "time": "timestamp",
         *       "nodes": [
         *         {
         *           "name": "actions_7d",
         *           "op": "count",
         *           "days": 7
         *         },
         *         {
         *           "name": "weighted_actions",
         *           "op": "sql",
         *           "column": "actions_7d",
         *           "from_feature": true,
         *           "expression": "SELECT input.x * :scale FROM input",
         *           "parameters": {
         *             "scale": 0.5
         *           }
         *         }
         *       ]
         *     }
         */
        Recipe: {
            name?: string;
            snapshot_id: string;
            /** @enum {string} */
            label_kind: "binary" | "regression" | "none";
            label?: string;
            threshold?: number;
            train_percent?: number;
            valid_percent?: number;
            user?: string;
            item?: string;
            group?: string;
            weight?: string;
            time?: string;
            available?: string;
            /** @description Optional per-row source completeness timestamp column */
            label_ready?: string;
            label_window_hours?: number;
            /** @description Exclusive event cutoff and inclusive final completeness watermark */
            as_of?: string;
            nodes: {
                name: string;
                /** @enum {string} */
                op: "number" | "hash" | "log" | "missing" | "count" | "mean" | "sum" | "cross" | "bucket" | "sql";
                column?: string;
                from_feature?: boolean;
                other_feature?: boolean;
                other?: string;
                days?: number;
                width?: number;
                /** @description One numeric scalar on X and optional Y, with named numeric parameters. */
                expression?: string;
                parameters?: {
                    [key: string]: number;
                };
            }[];
        };
    };
    responses: never;
    parameters: never;
    requestBodies: never;
    headers: never;
    pathItems: never;
}
export type $defs = Record<string, never>;
export interface operations {
    getHiveCapabilities: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Registered cluster and local materialization limits */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HiveAccess"];
                };
            };
        };
    };
    browseHive: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": {
                    database?: string;
                    table?: string;
                    search?: string;
                };
            };
        };
        responses: {
            /** @description Granted databases, tables, or table schema and granted partitions */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HiveList"] | components["schemas"]["HiveTable"];
                };
            };
        };
    };
    previewHive: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["HiveProjection"];
            };
        };
        responses: {
            /** @description Bounded sample of a selected partition and columns */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HiveSample"];
                };
            };
        };
    };
    freezeHive: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": {
                    parent_id: string;
                    tables: components["schemas"]["HiveInput"][];
                };
            };
        };
        responses: {
            /** @description New pure Hive snapshot of the selected projections with no joins */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Snapshot"];
                };
            };
            /** @description Parent snapshot changed */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
        };
    };
    listGrants: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Local materialization allowlist without credentials */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
        };
    };
    loadMovieLens: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": {
                    /** @constant */
                    driver: "movielens";
                    parent_id?: string;
                };
            };
        };
        responses: {
            /** @description Verified local MovieLens 100K snapshot */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Snapshot"];
                };
            };
        };
    };
    testPersonalConnection: {
        parameters: {
            query?: never;
            header: {
                "X-Studio-CSRF": string;
                "Idempotency-Key": string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "multipart/form-data": {
                    input: string;
                };
            };
        };
        responses: {
            /** @description Return this probe unchanged on read within ten minutes, in the same project and session. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ConnectionProbe"];
                };
            };
            /** @description Invalid form, connection, table or column names */
            422: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ImportError"];
                };
            };
            /** @description Studio request or data processing error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ImportError"];
                };
            };
        };
    };
    readPersonalConnection: {
        parameters: {
            query?: never;
            header: {
                "X-Studio-CSRF": string;
                "Idempotency-Key": string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "multipart/form-data": {
                    input: string;
                };
            };
        };
        responses: {
            /** @description Local replacement plan. Confirm with plan_id and digest via POST /snapshots to publish the snapshot. */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["UpdatePlan"];
                };
            };
            /** @description Unknown project or parent snapshot */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ImportError"];
                };
            };
            /** @description Invalid form, expired or mismatched probe, missing consent, invalid projection or unreadable data */
            422: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ImportError"];
                };
            };
            /** @description Studio request or data processing error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ImportError"];
                };
            };
        };
    };
    planCloudImport: {
        parameters: {
            query?: never;
            header: {
                "X-Studio-CSRF": string;
                "Idempotency-Key": string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "multipart/form-data": components["schemas"]["CloudImport"];
            };
        };
        responses: {
            /** @description Local replacement plan. Confirm with plan_id and digest via POST /snapshots to publish the snapshot. */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["UpdatePlan"];
                };
            };
            /** @description Unknown project or parent snapshot */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ImportError"];
                };
            };
            /** @description Invalid form, unsupported resource, rejected access or unreadable data */
            422: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ImportError"];
                };
            };
            /** @description Studio request or data processing error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ImportError"];
                };
            };
        };
    };
    importRegisteredProjection: {
        parameters: {
            query?: never;
            header: {
                "X-Studio-CSRF": string;
                "Idempotency-Key": string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": {
                    table: string;
                    parent_id?: string;
                    /**
                     * @description Start with one table and no joins. Use parent_id only to check the current snapshot at confirmation.
                     * @default false
                     */
                    independent?: boolean;
                    source_id: string;
                    relation: string;
                    batch_id?: string;
                    columns: string[];
                };
            };
        };
        responses: {
            /** @description Local replacement plan. Confirm with plan_id and digest via POST /snapshots to publish the snapshot. */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["UpdatePlan"];
                };
            };
        };
    };
    getGraphDraft: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                flow_id: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Editable definition with base_revision */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
        };
    };
    updateGraphDraft: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                flow_id: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": {
                    base_revision: number;
                    flow?: components["schemas"]["Flow"];
                    recipe?: components["schemas"]["Recipe"];
                };
            };
        };
        responses: {
            /** @description Updated revision */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Stale revision */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
        };
    };
    prepareUpload: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": {
                    table: string;
                    parent_id?: string;
                    /**
                     * @description Start with one table and no joins. Use parent_id only to check the current snapshot at confirmation.
                     * @default false
                     */
                    independent?: boolean;
                    /** @enum {string} */
                    mode: "replace" | "append" | "merge" | "patch";
                    key?: string;
                    /** @description Optional second column of a compound key */
                    second_key?: string;
                    delimiter?: string;
                    length: number;
                    /** @enum {string} */
                    extension: ".csv" | ".txt" | ".tsv" | ".xlsx";
                    sha256: string;
                    parts: string[];
                };
                "multipart/form-data": {
                    /** Format: binary */
                    file: string;
                    table: string;
                    parent_id?: string;
                    /**
                     * @description Set to 'true' to start with one table and no joins. Check parent_id only at confirmation.
                     * @default false
                     * @enum {string}
                     */
                    independent?: "true" | "false";
                    /** @enum {string} */
                    mode: "replace" | "append" | "merge" | "patch";
                    key?: string;
                    /** @description Optional second column of a compound key */
                    second_key?: string;
                    sha256?: string;
                    sheet?: string;
                    /** @enum {string} */
                    delimiter?: "" | "tab" | "comma" | "pipe" | "semicolon";
                };
            };
        };
        responses: {
            /** @description Choose one visible sheet before creating a plan. No cells or hidden names are returned. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["WorkbookChoice"];
                };
            };
            /** @description Multipart returns a plan. JSON declaration returns missing zero-based part indices. */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["UpdatePlan"] | components["schemas"]["UploadDeclaration"];
                };
            };
        };
    };
    uploadPart: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                upload_id: string;
                part: number;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "multipart/form-data": {
                    /** Format: binary */
                    part: string;
                };
            };
        };
        responses: {
            /** @description Validated and persisted 1 MiB part or final remainder */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
        };
    };
    completeUpload: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                upload_id: string;
            };
            cookie?: never;
        };
        requestBody?: {
            content: {
                "application/json": {
                    sheet?: string;
                };
            };
        };
        responses: {
            /** @description Choose one visible sheet before creating a plan. No cells or hidden names are returned. */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["WorkbookChoice"];
                };
            };
            /** @description Validated immutable update plan for a separate user confirmation */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["UpdatePlan"];
                };
            };
        };
    };
    listSnapshots: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Project snapshots newest first */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
        };
    };
    confirmUpload: {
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
                    digest: string;
                };
            };
        };
        responses: {
            /** @description Sealed snapshot */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Snapshot"];
                };
            };
            /** @description Current snapshot changed */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
        };
    };
    composeSnapshot: {
        parameters: {
            query?: never;
            header: {
                "X-Studio-CSRF": string;
                "Idempotency-Key": string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": {
                    /** @description ID of the current project snapshot */
                    parent_id: string;
                    tables: {
                        snapshot_id: string;
                        name: string;
                    }[];
                };
            };
        };
        responses: {
            /** @description Identical to the current snapshot */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Snapshot"];
                };
            };
            /** @description New snapshot ready for join editing */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Snapshot"];
                };
            };
            /** @description Project or source snapshot not found */
            404: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ImportError"];
                };
            };
            /** @description Current snapshot changed */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ImportError"];
                };
            };
            /** @description Invalid or duplicate table, incomplete Hive selection, revoked grant, damaged data or exceeded budget */
            422: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ImportError"];
                };
            };
            /** @description Studio request or data processing error */
            default: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["ImportError"];
                };
            };
        };
    };
    previewJoin: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["Flow"];
            };
        };
        responses: {
            /** @description First rows in snapshot order, schema and full join statistics */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Preview"];
                };
            };
        };
    };
    sealJoin: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["Flow"];
            };
        };
        responses: {
            /** @description Immutable validated snapshot and join definition */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Snapshot"];
                };
            };
        };
    };
    previewFeatures: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["Recipe"];
            };
        };
        responses: {
            /** @description Bounded preview and full train statistics */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["FeatureSummary"];
                };
            };
        };
    };
    listFeatureVersions: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Immutable recipes and input signatures */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
        };
    };
    sealFeatures: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["Recipe"];
            };
        };
        responses: {
            /** @description Named feature version */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["FeatureVersion"];
                };
            };
        };
    };
}
