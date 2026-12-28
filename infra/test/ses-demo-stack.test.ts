import * as cdk from 'aws-cdk-lib';
import { Match, Template } from 'aws-cdk-lib/assertions';
import test from 'node:test';
import assert from 'node:assert/strict';

import { SesDemoStack } from '../lib/ses-demo-stack';

const app = new cdk.App();
const stack = new SesDemoStack(app, 'TestSesDemoStack', {
  env: { account: '111111111111', region: 'ap-northeast-1' },
});
const template = Template.fromStack(stack);

test('runs one frontend, two backends, one MQ, and one database', () => {
  const services = Object.values(template.findResources('AWS::ECS::Service'));
  const desiredCounts = services
    .map((service) => Number(service.Properties.DesiredCount))
    .sort((a, b) => a - b);

  assert.equal(services.length, 4);
  assert.deepEqual(desiredCounts, [1, 1, 1, 2]);
  template.resourceCountIs('AWS::ECS::TaskDefinition', 4);
});

test('uses the MQ image published by the repository workflow', () => {
  template.hasParameter('MqImage', {
    Type: 'String',
    Default: 'ghcr.io/chyuqi/ses-mq:latest',
  });
});

test('keeps the demo stateless', () => {
  template.resourceCountIs('AWS::EFS::FileSystem', 0);
  template.resourceCountIs('AWS::RDS::DBInstance', 0);

  const taskDefinitions = Object.values(template.findResources('AWS::ECS::TaskDefinition'));
  for (const taskDefinition of taskDefinitions) {
    assert.equal(taskDefinition.Properties.Volumes, undefined);
  }
});

test('publishes one HTTP endpoint and routes API traffic to the backend', () => {
  template.resourceCountIs('AWS::ElasticLoadBalancingV2::LoadBalancer', 1);
  template.resourceCountIs('AWS::ElasticLoadBalancingV2::TargetGroup', 2);
  template.hasResourceProperties('AWS::ElasticLoadBalancingV2::ListenerRule', {
    Conditions: [
      {
        Field: 'path-pattern',
        PathPatternConfig: {
          Values: ['/api/*', '/healthz'],
        },
      },
    ],
  });
});

test('discovers MQ and PostgreSQL through private DNS', () => {
  template.resourceCountIs('AWS::ServiceDiscovery::PrivateDnsNamespace', 1);
  template.resourceCountIs('AWS::ServiceDiscovery::Service', 2);
  template.hasResourceProperties('AWS::ECS::TaskDefinition', {
    ContainerDefinitions: Match.arrayWith([
      Match.objectLike({
        Name: 'backend',
        Environment: Match.arrayWith([
          { Name: 'DB_HOST', Value: 'db.ses.local' },
          { Name: 'NATS_URL', Value: 'nats://mq.ses.local:4222' },
        ]),
      }),
    ]),
  });
});

