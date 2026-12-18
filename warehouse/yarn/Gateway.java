package org.readyrec.gateway;

import java.io.*;
import java.nio.file.Files;
import java.nio.file.LinkOption;
import java.nio.file.StandardCopyOption;
import java.security.MessageDigest;
import java.security.DigestInputStream;
import java.time.Instant;
import java.util.*;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import org.apache.hadoop.fs.*;
import org.apache.hadoop.security.UserGroupInformation;
import org.apache.hadoop.yarn.api.ApplicationClientProtocol;
import org.apache.hadoop.yarn.api.protocolrecords.GetApplicationsRequest;
import org.apache.hadoop.yarn.api.protocolrecords.KillApplicationRequest;
import org.apache.hadoop.yarn.api.records.ApplicationReport;
import org.apache.hadoop.yarn.client.ClientRMProxy;
import org.apache.hadoop.yarn.conf.YarnConfiguration;

/** 受信提交节点的 YARN/HDFS 适配器。应用、队列和根目录均须独立核对。 */
public final class Gateway {
    private static final ObjectMapper JSON = new ObjectMapper();
    private final YarnConfiguration conf = new YarnConfiguration();
    private final JsonNode config;
    private final java.nio.file.Path local;
    private final FileSystem fs;
    private final Path root;
    private final FileContext context;

    private Gateway() throws Exception {
        java.nio.file.Path cfg = new File(System.getenv("RR_SPARK_CONFIG")).toPath();
        check(cfg.isAbsolute());
        config = verified(cfg, System.getenv("RR_SPARK_CONFIG_SHA256"), 2 << 20);
        local = new File(config.get("root").asText()).toPath().toRealPath();
        Path path = new Path(config.get("worker_root").asText());
        fs = path.getFileSystem(conf);
        check("hdfs".equals(fs.getUri().getScheme()));
        context = FileContext.getFileContext(fs.getUri(), conf);
        root = fs.makeQualified(path);
        check(!root.isRoot() && fs.getFileStatus(root).isDirectory());
    }

    private static void check(boolean ok) throws IOException {
        if (!ok) throw new IOException("gateway verification failed");
    }

    private static String id(String name) throws IOException {
        check(name.matches("[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}"));
        return name;
    }

    private static String copy(InputStream input, OutputStream output) throws Exception {
        MessageDigest sha = MessageDigest.getInstance("SHA-256");
        try (InputStream in = new DigestInputStream(input, sha); OutputStream out = output) {
            byte[] buffer = new byte[131072];
            int n;
            while ((n = in.read(buffer)) >= 0) {
                if (out != null) out.write(buffer, 0, n);
            }
        }
        StringBuilder result = new StringBuilder();
        for (byte b: sha.digest()) result.append(String.format("%02x", b));
        return result.toString();
    }

    // 独占新名字，完整写入后再原子改名。丢应答时只允许复用原字节。
    private void put(java.nio.file.Path src, Path dest, String digest) throws Exception {
        check(Files.isRegularFile(src, LinkOption.NOFOLLOW_LINKS) && digest.matches("[0-9a-f]{64}"));
        if (!fs.exists(dest)) {
            Path temp = new Path(dest.getParent(), ".upload-" + UUID.randomUUID());
            try {
                check(copy(Files.newInputStream(src), fs.create(temp, false)).equals(digest));
                context.rename(temp, dest, Options.Rename.NONE);
            } finally {
                fs.delete(temp, false);
            }
        }
        check(copy(fs.open(dest), null).equals(digest));
    }

    private void upload(String name, String digest) throws Exception {
        put(local.resolve(id(name)), new Path(root, name), digest);
    }

    // 只解析实际通过摘要校验的那份字节，禁止核验后重开路径再取引用。
    private static JsonNode verified(java.nio.file.Path path, String digest, int limit) throws Exception {
        check(digest != null && digest.matches("[0-9a-f]{64}") && Files.isRegularFile(path, LinkOption.NOFOLLOW_LINKS));
        long size = Files.size(path);
        check(size > 0 && size <= limit);
        byte[] raw = new byte[(int) size];
        try (DataInputStream in = new DataInputStream(Files.newInputStream(path, LinkOption.NOFOLLOW_LINKS))) {
            in.readFully(raw);
            check(in.read() == -1);
        }
        check(copy(new ByteArrayInputStream(raw), null).equals(digest));
        return JSON.readTree(raw);
    }

    private JsonNode job(String attempt) throws Exception {
        JsonNode job = verified(local.resolve(id(attempt)), System.getenv("RR_SPARK_JOB_SHA256"), 2 << 20);
        check(attempt.equals(job.get("attempt_id").asText()));
        return job;
    }

    private void stage(String attempt, String digest) throws Exception {
        check(digest.equals(System.getenv("RR_SPARK_JOB_SHA256")));
        JsonNode job = job(attempt);
        check(!fs.exists(new Path(root, id(job.get("output_ref").asText()))));
        JsonNode plan = verified(local.resolve(id(job.get("plan_ref").asText())), job.get("plan_digest").asText(), 16 << 20);
        JsonNode files = null;
        if ("prepare".equals(job.get("phase").asText())) {
            files = verified(local.resolve(id(job.get("input_ref").asText())), job.get("input_digest").asText(), 16 << 20);
        }
        for (String role : Arrays.asList("plan", "budget", "input", "model", "grant", "feature", "scope")) {
            if (!job.has(role + "_digest")) continue;
            JsonNode source = job.has(role + "_ref") ? job : plan;
            upload(source.get(role + "_ref").asText(), job.get(role + "_digest").asText());
        }
        if (files != null) {
            for (JsonNode file: files) {
                upload(file.get("ref").asText(), file.get("sha256").asText());
            }
        }
        upload(attempt, digest);
    }

    // 只取成功尝试的清单和命名分片。返回控制进程前一次性公布，Go 会再次逐项核对。
    private void collect(JsonNode job) throws Exception {
        String name = id(job.get("output_ref").asText());
        java.nio.file.Path target = local.resolve(name);
        if (Files.exists(target, LinkOption.NOFOLLOW_LINKS)) return;
        Path from = new Path(root, name);
        java.nio.file.Path tmp = Files.createTempDirectory(local, ".fetch-");
        try {
            RemoteIterator<LocatedFileStatus> files = fs.listFiles(from, true);
            long remaining = Long.parseLong(System.getenv().getOrDefault("RR_FETCH_BYTES", "1073741824"));
            int count = 0;
            while (files.hasNext()) {
                LocatedFileStatus f = files.next();
                String rel = from.toUri().relativize(f.getPath().toUri()).getPath();
                if (rel.endsWith("/_SUCCESS")) continue;
                check(f.isFile() && !f.isSymlink() && ++count <= 1048576 && (remaining -= f.getLen()) >= 0);
                check(rel.matches("(result|metrics)\\.json|[a-zA-Z0-9_.-]+/bucket-[0-9]+/(files\\.json|[a-zA-Z0-9_.-]+\\.parquet)"));
                java.nio.file.Path dest = tmp.resolve(rel).normalize();
                check(dest.startsWith(tmp) && !rel.contains("../"));
                Files.createDirectories(dest.getParent());
                try (InputStream in = fs.open(f.getPath())) {
                    check(Files.copy(in, dest) == f.getLen());
                }
            }
            check(Files.isRegularFile(tmp.resolve("result.json")));
            Files.move(tmp, target, StandardCopyOption.ATOMIC_MOVE);
        } finally {
            if (Files.exists(tmp)) {
                try (java.util.stream.Stream<java.nio.file.Path> paths = Files.walk(tmp)) {
                    paths.sorted(Comparator.reverseOrder()).forEach(p -> p.toFile().delete());
                }
            }
        }
    }

    private void application(String op, String attempt, String remote) throws Exception {
        JsonNode job = job(attempt);
        String user = UserGroupInformation.getCurrentUser().getShortUserName();
        String queue = id(config.get("queue").asText());
        ApplicationClientProtocol client = ClientRMProxy.createRMProxy(conf, ApplicationClientProtocol.class);
        GetApplicationsRequest req = GetApplicationsRequest.newInstance();
        req.setUsers(Collections.singleton(user));
        req.setApplicationTags(Collections.singleton(attempt.toLowerCase(Locale.ROOT)));
        List<ApplicationReport> apps = client.getApplications(req).getApplicationList();
        check(apps.size() == 1);
        ApplicationReport app = apps.get(0);
        String appID = app.getApplicationId().toString();
        check((remote.isEmpty() || remote.equals(appID)) && user.equals(app.getUser()));
        check((queue.equals(app.getQueue()) || ("root." + queue).equals(app.getQueue()))
            && app.getApplicationTags().contains(attempt.toLowerCase(Locale.ROOT))
            && ("readyrec-" + attempt).equals(app.getName()) && "SPARK".equals(app.getApplicationType()));
        String state;
        switch (app.getYarnApplicationState()) {
            case KILLED: state = "cancelled"; break;
            case FAILED: state = "failed"; break;
            case FINISHED:
                state = "SUCCEEDED".equals(app.getFinalApplicationStatus().name()) ? "succeeded" : "failed";
                break;
            case RUNNING: state = "running"; break;
            default: state = "submitted";
        }
        if ("kill".equals(op)) {
            check(!remote.isEmpty() && ("running".equals(state) || "submitted".equals(state)));
            client.forceKillApplication(KillApplicationRequest.newInstance(app.getApplicationId()));
            return;
        }
        check("lookup".equals(op));
        if ("succeeded".equals(state)) collect(job);
        System.out.println(JSON.createObjectNode().put("attempt_id", attempt).put("remote_id", appID).put("state", state));
    }

    public static void main(String[] args) throws Exception {
        check(args.length == 3);
        Gateway gateway = new Gateway();
        if ("stage".equals(args[0])) gateway.stage(id(args[1]), args[2]);
        else gateway.application(args[0], id(args[1]), args[2]);
    }
}
