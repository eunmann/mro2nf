#!/usr/bin/env node
import * as cdk from 'aws-cdk-lib';
import { Mro2nfStack } from '../lib/stack.ts';

const app = new cdk.App();

// The input buckets every Batch instance mounts besides the work bucket:
// `npx cdk deploy -c mountBuckets=bucket-a,bucket-b`.
const mountBuckets = String(app.node.tryGetContext('mountBuckets') ?? '')
  .split(',')
  .map((b) => b.trim())
  .filter((b) => b !== '');

// Environment-agnostic: deploys to whatever account/region your AWS CLI is
// configured for, and synthesizes offline (the VPC uses Fn::GetAZs rather than an
// account-specific availability-zone lookup, so `cdk synth` works before creds).
// The root volume's provisioned gp3 throughput and IOPS, 1,000 MiB/s and 6,000
// unless set: `-c rootThroughputMiBps=2000 -c rootIops=8000`. Mountpoint's
// read cache per mounted bucket: `-c mountCacheMiB=51200`.
const contextNumber = (key: string): number | undefined => {
  const v = app.node.tryGetContext(key);
  if (v === undefined) return undefined;
  if (!/^[1-9]\d*$/.test(String(v))) {
    throw new Error(`${key}: ${JSON.stringify(v)} is not a positive whole number`);
  }
  return Number(v);
};

new Mro2nfStack(app, 'Mro2nfStack', {
  mountBuckets,
  mountCacheMiB: contextNumber('mountCacheMiB'),
  rootThroughputMiBps: contextNumber('rootThroughputMiBps'),
  rootIops: contextNumber('rootIops'),
});

app.synth();
