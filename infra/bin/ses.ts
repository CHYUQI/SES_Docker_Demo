#!/usr/bin/env node
import * as cdk from 'aws-cdk-lib';

import { SesDemoStack } from '../lib/ses-demo-stack';

const app = new cdk.App();

new SesDemoStack(app, 'SesDemoStack', {
  env: {
    account: process.env.CDK_DEFAULT_ACCOUNT,
    region: process.env.CDK_DEFAULT_REGION,
  },
  description:
    'Ephemeral SES demo on ECS Fargate: one frontend, two backends, one NATS MQ, and one PostgreSQL database',
});

app.synth();

