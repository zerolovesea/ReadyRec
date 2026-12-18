package org.readyrec.gateway;

import com.fasterxml.jackson.core.JsonParser;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import java.io.ByteArrayInputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.LinkOption;
import java.nio.file.StandardOpenOption;
import java.security.MessageDigest;
import java.time.Instant;
import java.time.LocalDate;
import java.util.UUID;
import org.apache.hadoop.conf.Configuration;
import org.apache.hadoop.fs.*;
import org.apache.hadoop.fs.permission.FsPermission;

/** 仅在部署侧显式指定的 HDFS 私有子目录发布不可变版本。 */
public final class Delivery {
    private static final ObjectMapper JSON = new ObjectMapper().enable(JsonParser.Feature.STRICT_DUPLICATE_DETECTION);
    private static final FsPermission PRIVATE = new FsPermission((short)0700);
    private final FileSystem fs;
    private final FileContext context;
    private final Path root, versions, destination;
    private final java.nio.file.Path local;
    private final String id;

    private static void check(boolean ok) throws IOException {
        if (!ok) throw new IOException("delivery verification failed");
    }

    private Delivery(String target, String delivery, String temp, boolean commit) throws Exception {
        check(target.equals(System.getenv("RR_HDFS_TARGET")) &&
            target.matches("readyrec-[A-Za-z0-9][A-Za-z0-9_-]{0,95}/deliveries"));
        check(delivery.matches("[A-Za-z0-9][A-Za-z0-9_.-]{0,127}"));
        id = delivery;
        java.nio.file.Path base = new java.io.File(temp).toPath();
        check(base.isAbsolute() && base.getFileName().toString().matches("rr-hdfs-[0-9]+") &&
            Files.isDirectory(base, LinkOption.NOFOLLOW_LINKS));
        local = base.toRealPath().resolve("versions").resolve(id);
        Configuration conf = new Configuration();
        check("hdfs".equals(FileSystem.getDefaultUri(conf).getScheme()));
        fs = FileSystem.get(conf);
        context = FileContext.getFileContext(fs.getUri(), conf);
        root = new Path(fs.getWorkingDirectory(), target);
        check(root.getParent().getParent().equals(fs.getWorkingDirectory()));
        directory(root.getParent(), false);
        directory(root, commit);
        versions = new Path(root, "versions");
        directory(versions, commit);
        destination = new Path(versions, id);
    }

    private void directory(Path dir, boolean create) throws IOException {
        if (create && !fs.exists(dir)) {
            try {
                context.mkdir(dir, PRIVATE, false);
            } catch (FileAlreadyExistsException exists) {
                // 并发初始化只共享已核验的目录。
            }
        }
        FileStatus st = fs.getFileLinkStatus(dir);
        check(st.isDirectory() && !st.isSymlink());
    }

    private static String copy(InputStream input, OutputStream output, long bytes) throws Exception {
        MessageDigest h = MessageDigest.getInstance("SHA-256");
        try (InputStream in = input; OutputStream out = output) {
            byte[] buf = new byte[131072];
            int n;
            while ((n = in.read(buf)) >= 0) {
                check((bytes -= n) >= 0);
                h.update(buf, 0, n);
                if (out != null) out.write(buf, 0, n);
            }
            check(bytes == 0);
        }
        StringBuilder hex = new StringBuilder();
        for (byte b : h.digest()) hex.append(String.format("%02x", b));
        return hex.toString();
    }

    private byte[] read(Path file, int max) throws Exception {
        FileStatus st = fs.getFileLinkStatus(file);
        check(st.isFile() && !st.isSymlink() && st.getLen() > 0 && st.getLen() <= max);
        byte[] data = new byte[(int)st.getLen()];
        try (FSDataInputStream in = fs.open(file)) {
            in.readFully(data);
            check(in.read() == -1);
        }
        return data;
    }

    private static String digest(byte[] raw) throws Exception {
        return copy(new ByteArrayInputStream(raw), null, raw.length);
    }

    private JsonNode manifest(byte[] raw) throws Exception {
        JsonNode m = JSON.readTree(raw);
        check(m.path("format").asInt() == 1 && id.equals(m.path("delivery_id").asText()) &&
            m.path("parts").isArray() && m.get("parts").size() > 0 && m.get("parts").size() % 2 == 0 &&
            m.get("parts").size() <= 32768 && m.path("config_hash").asText().matches("[0-9a-f]{64}") &&
            m.path("digest").asText().matches("[0-9a-f]{64}") && m.path("coverage_digest").asText().matches("[0-9a-f]{64}"));
        JsonNode s = m.path("spec");
        check(s.path("mode").asText().equals("append") && s.path("by").asText().matches("subject|item") &&
            s.path("scene").asText().matches("[a-z][a-z0-9_]{0,31}") &&
            s.path("expected_generation").isIntegralNumber() && s.get("expected_generation").asLong() >= 0);
        LocalDate.parse(s.path("business_date").asText());
        long remaining = 4294967296L, rows = 0, keys = 0;
        int i = 0;
        for (JsonNode p : m.get("parts")) {
            String path = (i % 2 == 0 ? "data" : "coverage") + String.format(java.util.Locale.ROOT, "/part-%05d.parquet", i/2);
            long n = p.path("rows").asLong(-1), size = p.path("bytes").asLong(-1);
            check(path.equals(p.path("relative_path").asText()) && size > 0 && size <= 33554432 &&
                (remaining -= size) >= 0 && n >= 0 && n <= 4096 && p.path("sha256").asText().matches("[0-9a-f]{64}"));
            if (i++ % 2 == 0) rows += n; else keys += n;
        }
        check(rows > 0 && keys > 0 && rows == m.path("row_count").asLong() && keys == m.path("keys").asLong());
        return m;
    }

    // 以实际 HDFS 字节核验完成标记和每一片。查证时另取回当前交付号供 Go 对账。
    private String verify(Path dir, boolean download) throws Exception {
        directory(dir, false);
        byte[] raw = read(new Path(dir, "manifest.json"), 8388608);
        byte[] seal = read(new Path(dir, "_SUCCESS"), 64);
        String marker = digest(raw);
        check(marker.equals(new String(seal, StandardCharsets.US_ASCII)));
        JsonNode meta = manifest(raw);
        if (download) {
            Files.createDirectory(local.getParent());
            Files.createDirectory(local);
            Files.write(local.resolve("manifest.json"), raw, StandardOpenOption.CREATE_NEW);
            Files.write(local.resolve("_SUCCESS"), seal, StandardOpenOption.CREATE_NEW);
        }
        check(fs.listStatus(dir).length == 4);
        for (String name : new String[]{"data","coverage"}) {
            Path role = new Path(dir, name);
            directory(role, false);
            check(fs.listStatus(role).length * 2 == meta.get("parts").size());
            if (download) Files.createDirectory(local.resolve(name));
        }
        for (JsonNode p : meta.get("parts")) {
            String name = p.get("relative_path").asText();
            Path file = new Path(dir, name);
            FileStatus st = fs.getFileLinkStatus(file);
            check(st.isFile() && !st.isSymlink() && st.getLen() == p.get("bytes").asLong());
            OutputStream out = download ? Files.newOutputStream(local.resolve(name), StandardOpenOption.CREATE_NEW) : null;
            check(copy(fs.open(file), out, st.getLen()).equals(p.get("sha256").asText()));
        }
        return marker;
    }

    private void put(String name, Path dir, long size, String expected) throws Exception {
        java.nio.file.Path src = local.resolve(name);
        check(Files.isRegularFile(src, LinkOption.NOFOLLOW_LINKS) && Files.size(src) == size);
        check(copy(Files.newInputStream(src, LinkOption.NOFOLLOW_LINKS), fs.create(new Path(dir,name),false), size).equals(expected));
    }

    private String publish(Path temp, JsonNode m, String marker) throws Exception {
        JsonNode spec = m.get("spec");
        String partition = spec.get("business_date").asText()+"_"+spec.get("scene").asText()+"_"+spec.get("by").asText();
        long generation = spec.get("expected_generation").asLong();
        Path fences = new Path(root,"fences");
        Path fence = new Path(fences,partition);
        directory(fences,true);
        directory(fence,true);
        Path lock = new Path(fence,".commit");
        try (FSDataOutputStream file = fs.create(lock,false)) {
            file.writeUTF(id);
        }
        boolean unresolved = false;
        try {
            if (fs.exists(destination)) {
                check(marker.equals(verify(destination,false)));
                return marker;
            }
            for (FileStatus entry : fs.listStatus(fence)) {
                String name = entry.getPath().getName();
                if (name.equals(".commit")) continue;
                check(entry.isDirectory() && !entry.isSymlink() && name.matches("[0-9]+"));
                if (Long.parseLong(name) > generation) return "STALE";
            }
            directory(new Path(fence, Long.toString(generation)),true);
            if (!Instant.parse(m.path("valid_until").asText()).isAfter(Instant.now())) return "STALE";
            unresolved = true;
            context.rename(temp, destination, Options.Rename.NONE);
            check(marker.equals(verify(destination,false)));
            unresolved = false;
            return marker;
        } finally {
            if (!unresolved) fs.delete(lock,false);
        }
    }

    private String commit() throws Exception {
        for (java.nio.file.Path dir : new java.nio.file.Path[]{local.getParent(),local,local.resolve("data"),local.resolve("coverage")})
            check(Files.isDirectory(dir,LinkOption.NOFOLLOW_LINKS));
        java.nio.file.Path manifest = local.resolve("manifest.json");
        check(Files.isRegularFile(manifest,LinkOption.NOFOLLOW_LINKS) && Files.size(manifest) <= 8388608);
        byte[] raw = Files.readAllBytes(manifest);
        JsonNode meta = manifest(raw);
        String marker = digest(raw);
        if (fs.exists(destination)) {
            check(marker.equals(verify(destination,false)));
            return marker;
        }
        Path temp = new Path(root,".delivery-"+UUID.randomUUID());
        context.mkdir(temp,PRIVATE,false);
        try {
            directory(new Path(temp,"data"),true);
            directory(new Path(temp,"coverage"),true);
            for (JsonNode p : meta.get("parts"))
                put(p.get("relative_path").asText(),temp,p.get("bytes").asLong(),p.get("sha256").asText());
            put("manifest.json",temp,raw.length,marker);
            put("_SUCCESS",temp,64,digest(marker.getBytes(StandardCharsets.US_ASCII)));
            check(marker.equals(verify(temp,false)));
            return publish(temp,meta,marker);
        } finally {
            // 只清理由本进程独占创建的随机暂存名。目标版本不参与清理。
            if (fs.exists(temp)) fs.delete(temp,true);
        }
    }

    public static void main(String[] args) throws Exception {
        check(args.length == 4 && ("commit".equals(args[0]) || "lookup".equals(args[0])));
        boolean commit = "commit".equals(args[0]);
        Delivery d = new Delivery(args[1],args[2],args[3],commit);
        String receipt = commit ? d.commit() : d.verify(d.destination,true);
        System.out.println(receipt.equals("STALE") ? receipt : "hdfs-"+receipt);
    }
}
