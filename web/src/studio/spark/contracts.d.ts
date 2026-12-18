export interface paths {
    "/": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["getSparkGraph"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/snapshots/{id}/train": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                id: components["parameters"]["ID"];
            };
            cookie?: never;
        };
        get?: never;
        put?: never;
        /** @description Train and evaluate a fixed binary PyTorch MLP on a registered subject-disjoint snapshot. */
        post: operations["trainSparkSnapshot"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/drafts": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["listSparkDrafts"];
        put?: never;
        post: operations["saveSparkDraft"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/plans": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["prepareSparkPlan"];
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
        get?: never;
        put?: never;
        post: operations["trainSparkGraph"];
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
                id: components["parameters"]["ID"];
            };
            cookie?: never;
        };
        get: operations["getSparkJob"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/runs/{id}/{action}": {
        parameters: {
            query?: never;
            header?: never;
            path: {
                id: components["parameters"]["ID"];
                action: components["schemas"]["Action"];
            };
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["changeSparkJob"];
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
        Graph: {
            enabled: boolean;
            queue: string;
            torch?: components["schemas"]["TorchStatus"];
            snapshots?: components["schemas"]["TrainingSnapshot"][];
            reason: string;
            database: string;
            prefix: string;
            items: components["schemas"]["Job"][];
        };
        TrainingSnapshot: {
            id: string;
            name: string;
            feature_date: string;
            label_date: string;
            columns: string[];
            folds: {
                [key: string]: number;
            };
            positive: number;
            negative: number;
            app: string;
            digest: string;
        };
        SnapshotTraining: {
            digest: string;
            version_name: string;
            epochs: number;
            batch_size: number;
            learning_rate: number;
        };
        /** @description Read-only device status from the configured PyTorch runner. A missing status disables GPU execution. */
        TorchStatus: {
            enabled: boolean;
            reason: string;
            device: string;
            version: string;
            memory_mb: number;
            free_mb: number;
            /** @description The worker has safetensors and the PyTorch operations required by LLM4Rec. */
            llm4rec_runtime?: boolean;
            /** @description The local SmolLM2-135M weights are readable. The worker verifies the checksum before use. */
            llm4rec_weights?: boolean;
            code_digest?: string;
            site_digest?: string;
        };
        /** @description Required for torch_* algorithms only. Inapplicable controls retain their defaults. HSTU and generative retrieval use sequence length, heads and layers with BPR. LLM4Rec uses BPR and a frozen, locally installed SmolLM2-135M backbone. WuKong accepts hidden widths and interaction depth. STEM and HiNet require a second label version and support configurable experts. HiNet also requires a scene column and, like multi-scene ranking, may only terminate a cascade. */
        TorchParams: {
            /** @enum {unknown} */
            optimizer: "adamw" | "adam" | "sgd";
            /** @enum {unknown} */
            scheduler: "none" | "cosine" | "plateau";
            batch_size: number;
            embedding_dim: number;
            dropout: number;
            clip: number;
            patience: number;
            sequence_length: number;
            heads: number;
            layers: number;
            experts: number;
            temperature: number;
            amp: boolean;
            session_gap_minutes: number;
            secondary_version: string;
            secondary_weight: number;
            utility: number;
            scene_index: number;
            /** @enum {unknown} */
            sampling: "observed" | "uniform" | "popular";
        };
        /** @description Measurements for completed epochs as reported by the GPU runner. Absent measurements must not be interpreted as zeros. */
        TorchProgress: {
            best_epoch: number;
            device: string;
            torch_version: string;
            epochs: {
                [key: string]: number;
            }[];
        };
        Resources: {
            /** @description Hive uses actual feature rows. MovieLens allows 100000 or 1000000 or 1800000. PyTorch only accepts original-size inputs of at most 100000 rows. */
            rows: number;
            /** @enum {integer} */
            executors: 1 | 2;
            /** @enum {integer} */
            cores: 1 | 2;
            /** @enum {integer} */
            memory_mb: 1024 | 2048;
        };
        Proposal: components["schemas"]["Resources"] & {
            config: components["schemas"]["Config"];
            cascade?: components["schemas"]["Cascade"];
        };
        GPUInfo: {
            device: string;
            version: string;
            memory_mb: number;
            code_digest?: string;
            site_digest?: string;
            secondary_digest?: string;
        };
        Cascade: {
            nodes: components["schemas"]["CascadeNode"][];
        };
        CascadeNode: {
            id: string;
            /** @enum {unknown} */
            stage: "recall" | "coarse" | "rank" | "rerank";
            x: number;
            y: number;
            inputs: string[];
            weight: number;
            limit: number;
            diversity: number;
            config: components["schemas"]["Config"];
            /** @enum {integer} */
            executors: 1 | 2;
            /** @enum {integer} */
            cores: 1 | 2;
            /** @enum {integer} */
            memory_mb: 1024 | 2048;
        };
        NodeRun: {
            id: string;
            /** @enum {unknown} */
            state: "queued" | "training" | "trained" | "predicting" | "predicted" | "failed" | "cancelled" | "unknown";
            metrics: {
                [key: string]: number;
            };
            torch?: components["schemas"]["TorchProgress"];
            app?: string;
            train_app?: string;
            error?: string;
        };
        Config: {
            name: string;
            version_name: string;
            /** @enum {unknown} */
            algorithm: "popular" | "content" | "itemcf" | "hybrid" | "rank_lr" | "logistic" | "linear" | "rank_mlp" | "mlp" | "fm" | "rank_fm" | "kmeans" | "forest_classifier" | "forest_regressor" | "isolation_forest" | "variance" | "correlation" | "torch_mlp" | "torch_regression" | "torch_dnn" | "torch_dot" | "torch_two_tower" | "torch_youtube_dnn" | "torch_gru4rec" | "torch_sasrec" | "torch_bert4rec" | "torch_hgru" | "torch_hstu" | "torch_generative" | "torch_llm4rec" | "torch_deepfm" | "torch_wide_deep" | "torch_dcn" | "torch_wukong" | "torch_din" | "torch_dien" | "torch_shared_bottom" | "torch_mmoe" | "torch_ple" | "torch_esmm" | "torch_stem" | "torch_hinet" | "torch_multiscene" | "torch_joint";
            feature_version: string;
            params: {
                top_k: number;
                group_limit: number;
                pool: number;
                timeout: number;
                epochs: number;
                learning_rate: number;
                l2: number;
                tolerance: number;
                threshold: number;
                loss: string;
                positive_weight: number;
                negative_ratio: number;
                seed: number;
                variance: number;
                correlation: number;
                selector: string;
                huber: number;
                intercept: boolean;
                routes: string[];
                /** @description PyTorch allows up to 256 units per layer. Scala supports up to 128. */
                hidden?: number[];
                torch?: components["schemas"]["TorchParams"];
                forest?: {
                    trees: number;
                    depth: number;
                    min_leaf: number;
                    row_fraction: number;
                    max_samples: number;
                    column_fraction: number;
                    bootstrap: boolean;
                    patience: number;
                    permutation: boolean;
                    contamination: number;
                    review_budget: number;
                };
                factors?: number;
                clusters?: number;
            };
        };
        SparkDraft: components["schemas"]["Proposal"] & {
            id: string;
            /** Format: date-time */
            created_at: string;
            hive?: boolean;
            feature_name: string;
            signature: string;
        };
        Plan: components["schemas"]["Proposal"] & {
            id: string;
            digest: string;
            feature_name: string;
            hive?: boolean;
            columns: string[];
            signature: string;
            /** Format: date-time */
            expires: string;
            input_digest?: string;
            snapshot?: components["schemas"]["TrainingSnapshot"];
            worker_digest?: string;
            site_digest?: string;
            gpu?: components["schemas"]["GPUInfo"];
            node_gpus?: {
                [key: string]: components["schemas"]["GPUInfo"];
            };
            operators: string[];
            folds?: {
                train: number;
                valid: number;
                test: number;
            };
        };
        /** @enum {unknown} */
        Action: "approve" | "reject" | "predict" | "publish" | "deliver" | "check" | "cancel" | "retry" | "benchmark";
        Change: {
            revision: number;
            digest: string;
            reason?: string;
            /** @enum {unknown} */
            sink?: "user" | "detail";
            /** Format: date */
            date?: string;
            scene?: string;
            /** @enum {unknown} */
            format?: "yyyyMMdd" | "yyyy-MM-dd";
        };
        Target: {
            /** @enum {unknown} */
            sink: "user" | "detail";
            database: string;
            table: string;
            columns: string[];
            partitions: string[];
        };
        Receipt: {
            delivery_id: string;
            sql: string;
            row_count: number;
            subjects: number;
            rows: string[][];
            /** @enum {unknown} */
            sink: "user" | "detail";
            date: string;
            scene: string;
            /** @enum {unknown} */
            format: "yyyyMMdd" | "yyyy-MM-dd";
            /** Format: date-time */
            verified_at: string;
        };
        Job: {
            id: string;
            plan: components["schemas"]["Plan"];
            torch?: components["schemas"]["TorchProgress"];
            /** @enum {unknown} */
            state: "training" | "trained" | "approved" | "predicting" | "predicted" | "published" | "writing" | "delivered" | "checking" | "failed" | "cancelled" | "unknown" | "rejected" | "benchmarking" | "benchmarked";
            revision: number;
            digest: string;
            /** Format: date-time */
            created_at: string;
            /** Format: date-time */
            updated_at: string;
            stage?: string;
            /** @enum {unknown} */
            phase?: "train" | "predict" | "deliver" | "check" | "benchmark";
            cancel?: boolean;
            error: string;
            logs: string[];
            node_runs?: components["schemas"]["NodeRun"][];
            metrics: {
                [key: string]: number;
            };
            applications: string[];
            targets: components["schemas"]["Target"][];
            receipt?: components["schemas"]["Receipt"];
            model_digest?: string;
            output_digest?: string;
            decision?: string;
            /** Format: date-time */
            approved_at?: string;
            generation?: number;
            benchmarks?: {
                [key: string]: number;
            }[];
            preview?: string[][];
        };
    };
    responses: {
        /** @description 集群任务和最近的核验状态 */
        Job: {
            headers: {
                [name: string]: unknown;
            };
            content: {
                "application/json": components["schemas"]["Job"];
            };
        };
    };
    parameters: {
        ID: string;
    };
    requestBodies: never;
    headers: never;
    pathItems: never;
}
export type $defs = Record<string, never>;
export interface operations {
    getSparkGraph: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description 当前项目的授权范围与任务历史 */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Graph"];
                };
            };
        };
    };
    trainSparkSnapshot: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                id: components["parameters"]["ID"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["SnapshotTraining"];
            };
        };
        responses: {
            200: components["responses"]["Job"];
            202: components["responses"]["Job"];
            /** @description 快照已更新、版本名重复或队列占用 */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
        };
    };
    listSparkDrafts: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Project-scoped Spark settings, newest first */
            200: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": {
                        items: components["schemas"]["SparkDraft"][];
                    };
                };
            };
        };
    };
    saveSparkDraft: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["Proposal"];
            };
        };
        responses: {
            /** @description Saved configuration only, without a queue submission or a reserved version name */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["SparkDraft"];
                };
            };
        };
    };
    prepareSparkPlan: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["Proposal"];
            };
        };
        responses: {
            /** @description 固定特征版本、模型参数及资源 */
            201: {
                headers: {
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["Plan"];
                };
            };
        };
    };
    trainSparkGraph: {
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
            200: components["responses"]["Job"];
            202: components["responses"]["Job"];
            /** @description 相同模型版本已存在、队列占用或计划过期 */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description 混合编排提交端连接或启动环境检查失败，或版本登记不可用 */
            503: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
        };
    };
    getSparkJob: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                id: components["parameters"]["ID"];
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            200: components["responses"]["Job"];
        };
    };
    changeSparkJob: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                id: components["parameters"]["ID"];
                action: components["schemas"]["Action"];
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["Change"];
            };
        };
        responses: {
            200: components["responses"]["Job"];
            202: components["responses"]["Job"];
            /** @description 已过期的操作或版本摘要冲突 */
            409: {
                headers: {
                    [name: string]: unknown;
                };
                content?: never;
            };
        };
    };
}
