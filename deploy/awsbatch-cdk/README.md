# Live AWS test infrastructure (CDK)

Minimal, self-contained AWS CDK app that provisions exactly what's needed to run
a transpiled Martian→Nextflow pipeline live, for **both** cloud targets:

| Resource | Used by |
|---|---|
| S3 bucket (work dir + outputs) | `awsbatch` + `healthomics` |
| ECR repo `mro2nf-runtime` (the runtime image and the pipeline images built FROM it) | both |
| VPC (public subnets, S3 gateway endpoint, no NAT) | `awsbatch` |
| Batch compute environment + job queue + instance and job roles, its instances mounting the input buckets at `/mnt/s3` | `awsbatch` |
| HealthOmics service role + ECR pull policy | `healthomics` |

It's an **example**, not a hardened deployment (public subnets, spot instances,
`DESTROY` removal policies for [easy teardown](#teardown)).

It does not leave security defaults to the account: the instances' root
volumes are encrypted with the account's default EBS key and the bucket with
S3-managed keys, the bucket blocks public access and refuses requests without
TLS, HealthOmics may assume its role and pull from the repository only for
this account's runs, and the role writes logs only to HealthOmics' log group,
`/aws/omics/WorkflowLog`. `npm test` asserts each of these on the synthesized
template.

## Cost

Designed to cost **≈ $0 while idle** and only a few cents per test run:

- **No always-on compute.** Batch runs `minvCpus: 0`, so it keeps **zero
  instances between runs** and scales up only while a job is queued, on **spot**
  (~70% cheaper). A tiny test pipeline runs in minutes on 1–2 vCPUs → cents.
- **No NAT gateway** (~$32/mo each) and **no EFS/Lustre** — public subnets + a
  free S3 gateway endpoint are used instead. (Nextflow uses S3 as its work dir,
  so unlike the MRP/Batch pattern it needs no shared filesystem.)
- **Storage is bounded.** Objects under S3 `work/` (Nextflow's intermediate
  work dir) expire after 14 days and incomplete uploads are aborted; ECR keeps
  only the 5 newest runtime images (tags starting `runtime`, below) and the 20
  newest pipeline images, so pipeline pushes never expire the runtime image.
  Final
  outputs are kept until you delete them or run `cdk destroy`: `results/` (the
  Batch `-output-dir` below) and
  `omics-out/` (the HealthOmics `--output-uri`: each run's outputs below
  `<run-id>/`, and its logs). Idle storage is a few hundred MB (the image) plus your outputs.
- **HealthOmics** has no idle cost — you're billed per run (omics instance-hours
  + run storage) only while a run executes. Keep the default **DYNAMIC** run
  storage; do **not** request STATIC (it provisions ≥1,200 GiB of Lustre and is
  expensive). A tiny test run is well under a dollar.

The only knobs that could raise the bill are user-driven: launching very large
pipelines (capped here at `maxvCpus: 256`, so a wide parallel run is not vCPU
starved; still $0 idle on spot + `minvCpus: 0`), or leaving data in S3/ECR. Run
`cdk destroy` when done.

Each instance's 500 GiB gp3 root volume is provisioned at 1,000 MiB/s and
6,000 IOPS: Nextflow copies every task input onto it before the task runs, and
at gp3's default 125 MiB/s that copy is disk-bound. On CellRanger these
settings staged and computed as fast as gp3's maxima (2,000 MiB/s, 80,000 IOPS),
where staging tops out at the S3 download rate (~400–500 MB/s); the IOPS leave
headroom over the measured peak of ~4,000. Above the defaults this costs about
$0.07 per instance-hour in us-east-1, billed only while an instance runs; an
instance type's own EBS bandwidth caps what it uses.
`-c rootThroughputMiBps=<125–2000> -c rootIops=<3000–80000>` sets other values.

A job no instance can ever fit (more vCPUs or memory than any instance type
offers, or than `maxvCpus`) would wait at the head of the queue forever and
hold back every job behind it. The queue cancels such a job after 10 minutes,
so its run fails naming the task instead of hanging. A job waiting only on
spot capacity keeps waiting.

## Prerequisites

- Node 24+ and the AWS CDK: `npm i -g aws-cdk` (or use the local `npx cdk`).
- AWS credentials in your environment (the live test credentials).
- Go 1.27 and `make` (to build mro2nf), Docker (to build the images) and
  Nextflow (for the Batch run).

## Deploy

```bash
cd deploy/awsbatch-cdk
npm install
npx cdk bootstrap          # once per account/region
npx cdk deploy -c mountBuckets=<input-bucket>,<reference-bucket>   # prints the outputs below
```

Outputs: `Region`, `WorkBucketName`, `EcrRepoUri`, `BatchJobQueue`,
`BatchJobRoleArn`, `OmicsRoleArn`.

`mountBuckets` names the buckets holding the pipeline's inputs, comma-separated;
the work bucket is always mounted, so `-c mountBuckets=...` can be left out when
the inputs live there. A run reads the inputs of a mounted bucket in place,
sparing their downloads, and a stage that records an input's path for
another task to open needs it. The instance, job and HealthOmics roles may read
only the work bucket and these, so every bucket holding an input belongs in
`mountBuckets`, HealthOmics runs' too: a run would stage an input of any other
bucket and fail to download it. Each Batch instance installs
[Mountpoint for S3](https://github.com/awslabs/mountpoint-s3) at boot, the
release `MOUNTPOINT_VERSION` in `lib/stack.ts` names, checked against the
rpm's SHA-256 pinned beside it, and
mounts every one of them read-only at `/mnt/s3/<bucket>` (`S3_MOUNT_ROOT` in
`lib/stack.ts`), caching up to `-c mountCacheMiB=<MiB>` of each bucket's reads
on the instance's root volume: by default 100 GiB, or less when the caches
together would pass half the volume. The compute
environment runs Amazon Linux 2023, whose `dnf` installs Mountpoint. Deploy
again with a new list to change it: the compute environment then launches its
new instances from the new launch template version.

Two limits:

- The roles get no KMS permissions. For a bucket encrypted with your own KMS
  key, grant them `kms:Decrypt` on it.
- The compute environment has no GPU instances, so a pipeline with a GPU stage
  needs a GPU compute environment added to the queue.

## Run on AWS Batch + S3

One transpiled project runs on every target; `-profile` chooses it
([Profiles](../../docs/usage.md#profiles)), every task in the one image
`--mro2nf_image` names: the pipeline's image, built FROM the runtime image
(`deploy/runtime/Dockerfile`) with the pipeline's code at the paths it was
transpiled from ([Container images](../../docs/usage.md#container-images)).

```bash
# 1. from the repository's root, build mro2nf and transpile (the same project
#    serves Batch and HealthOmics)
cd ../..
make build
./mro2nf -o out testdata/split_test/pipeline.mro

# 2. build + push the runtime image, its mre stamped with the build of the
#    mro2nf that transpiled step 1's project, which PLAN requires, then the
#    pipeline's image FROM it with the fixture at the path step 1 transpiled
#    it from (linux/amd64 compute)
aws ecr get-login-password --region <Region> | docker login --username AWS --password-stdin <EcrRepoUri>
docker build --platform linux/amd64 --build-arg VERSION="$(./mro2nf -version | cut -d' ' -f2)" -t <EcrRepoUri>:runtime -f deploy/runtime/Dockerfile .
docker push <EcrRepoUri>:runtime
cat > split_test.Dockerfile <<EOF
FROM <EcrRepoUri>:runtime
COPY . $PWD/testdata/split_test/
EOF
docker build --platform linux/amd64 -t <EcrRepoUri>:split_test -f split_test.Dockerfile testdata/split_test
docker push <EcrRepoUri>:split_test

# 3. run; a site config names the queue, the region and the tasks' role
cd out
cat > batch.config <<'EOF'
process.queue = '<BatchJobQueue>'
aws.region = '<Region>'
aws.batch.jobRole = '<BatchJobRoleArn>'
EOF
nextflow run main.nf -profile awsbatch -c batch.config \
    --mro2nf_image <EcrRepoUri>:split_test \
    -work-dir s3://<WorkBucketName>/work \
    -output-dir s3://<WorkBucketName>/results
```

Keep `-output-dir` on S3: the default `results` publishes to the head node's
working dir, and the work dir expires after 14 days. The head node publishes
the outputs with your credentials; every task's container gets the job role's,
which may read the work bucket and the mounted buckets and write only below
`work/`, never delete. Keep `-work-dir` at `s3://<WorkBucketName>/work`: a
task fails to upload its files to any other work dir. A run whose config names
no job role gives its containers the instance role's credentials, which may
also write and delete anywhere in the work bucket, `results/` included. The job
role is no barrier to hostile stage code: Batch runs these containers on the
host's network, where the instance's metadata service may hand them the instance
role. Pass entry files as
`s3://` URIs (a `-params-file` or `--<input>`); the `awsbatch` profile refuses
a head-node path. The profile reads an input of a mounted bucket in place
through the mount: a stage receives `s3://<bucket>/<key>` as
`/mnt/s3/<bucket>/<key>`, the same path in every task, as `mrp` passes the
path it was given, and no task downloads it. An input of a bucket the
instances do not mount, neither the work bucket nor one in `mountBuckets`, is
one this stack's roles may not read: the run stages it, as on every
other profile, and its download fails with AccessDenied. Every input bucket
belongs in `mountBuckets`. The mount is read-only.

## Run on AWS HealthOmics

```bash
# 1-2. transpile and push the pipeline's image, as for Batch
# 3. from the project directory, package with the image pinned by digest, then
#    register, wait until the workflow is active, and run
cd out
IMAGE=$(docker inspect --format '{{index .RepoDigests 0}}' <EcrRepoUri>:split_test)
./package.sh "$IMAGE"   # builds workflow.zip
WF=$(aws omics create-workflow --engine NEXTFLOW --main main.nf \
    --definition-zip fileb://workflow.zip \
    --parameter-template file://parameter-template.json \
    --query 'id' --output text)
aws omics wait workflow-active --id "$WF"
echo '{"values": [5, 6, 7]}' > inputs.json
aws omics start-run --workflow-id "$WF" --role-arn <OmicsRoleArn> \
    --parameters file://inputs.json \
    --output-uri s3://<WorkBucketName>/omics-out
```

The workflow pins the image, so every run executes the code it was
validated with; the parameter template declares only the pipeline's inputs
and `mro2nf_overrides`, so a run cannot name another image. See
[Parameters](../../docs/usage.md#parameters) for the launch parameters and
[Profiles](../../docs/usage.md#profiles) for the other profiles.

## Teardown

From `deploy/awsbatch-cdk`:

```bash
npx cdk destroy
```

This deletes the work bucket with every output in it, and the image repository.
It leaves what the stack did not create: the `cdk bootstrap` stack
(`CDKToolkit`) and the CloudWatch log groups of the runs, such as
`/aws/batch/job` and `/aws/omics/WorkflowLog`.
