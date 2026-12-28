import * as cdk from 'aws-cdk-lib';
import * as ec2 from 'aws-cdk-lib/aws-ec2';
import * as ecs from 'aws-cdk-lib/aws-ecs';
import * as elbv2 from 'aws-cdk-lib/aws-elasticloadbalancingv2';
import * as logs from 'aws-cdk-lib/aws-logs';
import * as secretsmanager from 'aws-cdk-lib/aws-secretsmanager';
import * as servicediscovery from 'aws-cdk-lib/aws-servicediscovery';
import { Construct } from 'constructs';

export class SesDemoStack extends cdk.Stack {
  constructor(scope: Construct, id: string, props?: cdk.StackProps) {
    super(scope, id, props);

    const frontendImage = new cdk.CfnParameter(this, 'FrontendImage', {
      type: 'String',
      default: 'ghcr.io/chyuqi/ses-frontend:latest',
      description: 'Frontend container image',
    });
    const backendImage = new cdk.CfnParameter(this, 'BackendImage', {
      type: 'String',
      default: 'ghcr.io/chyuqi/ses-backend:latest',
      description: 'Backend container image',
    });
    const mqImage = new cdk.CfnParameter(this, 'MqImage', {
      type: 'String',
      default: 'ghcr.io/chyuqi/ses-mq:latest',
      description: 'NATS JetStream container image built by the repository workflow',
    });
    const databaseImage = new cdk.CfnParameter(this, 'DatabaseImage', {
      type: 'String',
      default: 'postgres:16-alpine',
      description: 'PostgreSQL container image',
    });

    const vpc = new ec2.Vpc(this, 'Vpc', {
      maxAzs: 2,
      natGateways: 1,
    });

    const namespace = new servicediscovery.PrivateDnsNamespace(this, 'ServiceNamespace', {
      name: 'ses.local',
      vpc,
    });

    const cluster = new ecs.Cluster(this, 'Cluster', {
      vpc,
      clusterName: 'ses-demo',
    });

    const logGroup = new logs.LogGroup(this, 'Logs', {
      logGroupName: '/ecs/ses-demo',
      retention: logs.RetentionDays.ONE_WEEK,
      removalPolicy: cdk.RemovalPolicy.DESTROY,
    });

    const albSecurityGroup = new ec2.SecurityGroup(this, 'AlbSecurityGroup', {
      vpc,
      description: 'Public HTTP access to the SES demo load balancer',
      allowAllOutbound: true,
    });
    albSecurityGroup.addIngressRule(ec2.Peer.anyIpv4(), ec2.Port.tcp(80), 'Public HTTP');

    const frontendSecurityGroup = new ec2.SecurityGroup(this, 'FrontendSecurityGroup', {
      vpc,
      description: 'Frontend tasks accept traffic from the load balancer',
    });
    const backendSecurityGroup = new ec2.SecurityGroup(this, 'BackendSecurityGroup', {
      vpc,
      description: 'Backend tasks accept traffic from the load balancer',
    });
    const mqSecurityGroup = new ec2.SecurityGroup(this, 'MqSecurityGroup', {
      vpc,
      description: 'NATS MQ accepts connections from backend tasks',
    });
    const databaseSecurityGroup = new ec2.SecurityGroup(this, 'DatabaseSecurityGroup', {
      vpc,
      description: 'PostgreSQL accepts connections from backend tasks',
    });

    frontendSecurityGroup.addIngressRule(albSecurityGroup, ec2.Port.tcp(80), 'HTTP from ALB');
    backendSecurityGroup.addIngressRule(albSecurityGroup, ec2.Port.tcp(8080), 'API from ALB');
    mqSecurityGroup.addIngressRule(backendSecurityGroup, ec2.Port.tcp(4222), 'NATS from backend');
    databaseSecurityGroup.addIngressRule(
      backendSecurityGroup,
      ec2.Port.tcp(5432),
      'PostgreSQL from backend',
    );

    const databaseCredentials = new secretsmanager.Secret(this, 'DatabaseCredentials', {
      description: 'Generated PostgreSQL credentials for the ephemeral SES demo',
      generateSecretString: {
        secretStringTemplate: JSON.stringify({ username: 'ses' }),
        generateStringKey: 'password',
        passwordLength: 32,
        excludePunctuation: true,
      },
      removalPolicy: cdk.RemovalPolicy.DESTROY,
    });

    const logDriver = ecs.LogDrivers.awsLogs({
      streamPrefix: 'ecs',
      logGroup,
    });

    const mqTaskDefinition = new ecs.FargateTaskDefinition(this, 'MqTaskDefinition', {
      cpu: 256,
      memoryLimitMiB: 512,
    });
    mqTaskDefinition.addContainer('mq', {
      image: ecs.ContainerImage.fromRegistry(mqImage.valueAsString),
      essential: true,
      command: ['-js', '-sd', '/data', '-m', '8222'],
      portMappings: [{ containerPort: 4222 }],
      logging: logDriver,
      healthCheck: {
        command: ['CMD-SHELL', 'wget -q -O /dev/null http://127.0.0.1:8222/healthz'],
        interval: cdk.Duration.seconds(10),
        timeout: cdk.Duration.seconds(5),
        retries: 5,
        startPeriod: cdk.Duration.seconds(10),
      },
    });

    const mqService = new ecs.FargateService(this, 'MqService', {
      cluster,
      taskDefinition: mqTaskDefinition,
      desiredCount: 1,
      securityGroups: [mqSecurityGroup],
      vpcSubnets: { subnetType: ec2.SubnetType.PRIVATE_WITH_EGRESS },
      assignPublicIp: false,
      minHealthyPercent: 0,
      maxHealthyPercent: 100,
      circuitBreaker: { rollback: true },
      cloudMapOptions: {
        cloudMapNamespace: namespace,
        name: 'mq',
        dnsRecordType: servicediscovery.DnsRecordType.A,
        dnsTtl: cdk.Duration.seconds(30),
      },
    });

    const databaseTaskDefinition = new ecs.FargateTaskDefinition(this, 'DatabaseTaskDefinition', {
      cpu: 512,
      memoryLimitMiB: 1024,
    });
    databaseCredentials.grantRead(databaseTaskDefinition.obtainExecutionRole());
    databaseTaskDefinition.addContainer('db', {
      image: ecs.ContainerImage.fromRegistry(databaseImage.valueAsString),
      essential: true,
      portMappings: [{ containerPort: 5432 }],
      environment: {
        POSTGRES_DB: 'ses',
        POSTGRES_USER: 'ses',
      },
      secrets: {
        POSTGRES_PASSWORD: ecs.Secret.fromSecretsManager(databaseCredentials, 'password'),
      },
      logging: logDriver,
      healthCheck: {
        command: ['CMD-SHELL', 'pg_isready -U "$POSTGRES_USER" -d "$POSTGRES_DB"'],
        interval: cdk.Duration.seconds(10),
        timeout: cdk.Duration.seconds(5),
        retries: 5,
        startPeriod: cdk.Duration.seconds(10),
      },
    });

    const databaseService = new ecs.FargateService(this, 'DatabaseService', {
      cluster,
      taskDefinition: databaseTaskDefinition,
      desiredCount: 1,
      securityGroups: [databaseSecurityGroup],
      vpcSubnets: { subnetType: ec2.SubnetType.PRIVATE_WITH_EGRESS },
      assignPublicIp: false,
      minHealthyPercent: 0,
      maxHealthyPercent: 100,
      circuitBreaker: { rollback: true },
      cloudMapOptions: {
        cloudMapNamespace: namespace,
        name: 'db',
        dnsRecordType: servicediscovery.DnsRecordType.A,
        dnsTtl: cdk.Duration.seconds(30),
      },
    });

    const backendTaskDefinition = new ecs.FargateTaskDefinition(this, 'BackendTaskDefinition', {
      cpu: 512,
      memoryLimitMiB: 1024,
    });
    databaseCredentials.grantRead(backendTaskDefinition.obtainExecutionRole());
    backendTaskDefinition.addContainer('backend', {
      image: ecs.ContainerImage.fromRegistry(backendImage.valueAsString),
      essential: true,
      entryPoint: ['/bin/sh', '-c'],
      command: [
        'export DB_DSN="postgres://$DB_USERNAME:$DB_PASSWORD@$DB_HOST:$DB_PORT/$DB_NAME?sslmode=disable"; exec /usr/local/bin/ses-backend',
      ],
      portMappings: [{ containerPort: 8080 }],
      environment: {
        PORT: '8080',
        DB_HOST: 'db.ses.local',
        DB_PORT: '5432',
        DB_NAME: 'ses',
        NATS_URL: 'nats://mq.ses.local:4222',
      },
      secrets: {
        DB_USERNAME: ecs.Secret.fromSecretsManager(databaseCredentials, 'username'),
        DB_PASSWORD: ecs.Secret.fromSecretsManager(databaseCredentials, 'password'),
      },
      logging: logDriver,
      healthCheck: {
        command: ['CMD-SHELL', 'wget -q -O /dev/null http://127.0.0.1:8080/healthz'],
        interval: cdk.Duration.seconds(10),
        timeout: cdk.Duration.seconds(5),
        retries: 5,
        startPeriod: cdk.Duration.seconds(20),
      },
    });

    const backendService = new ecs.FargateService(this, 'BackendService', {
      cluster,
      taskDefinition: backendTaskDefinition,
      desiredCount: 2,
      securityGroups: [backendSecurityGroup],
      vpcSubnets: { subnetType: ec2.SubnetType.PRIVATE_WITH_EGRESS },
      assignPublicIp: false,
      minHealthyPercent: 100,
      maxHealthyPercent: 200,
      circuitBreaker: { rollback: true },
    });

    const frontendTaskDefinition = new ecs.FargateTaskDefinition(this, 'FrontendTaskDefinition', {
      cpu: 256,
      memoryLimitMiB: 512,
    });
    frontendTaskDefinition.addContainer('frontend', {
      image: ecs.ContainerImage.fromRegistry(frontendImage.valueAsString),
      essential: true,
      portMappings: [{ containerPort: 80 }],
      logging: logDriver,
      healthCheck: {
        command: ['CMD-SHELL', 'wget -q -O /dev/null http://127.0.0.1:80/index.html'],
        interval: cdk.Duration.seconds(10),
        timeout: cdk.Duration.seconds(5),
        retries: 5,
        startPeriod: cdk.Duration.seconds(10),
      },
    });

    const frontendService = new ecs.FargateService(this, 'FrontendService', {
      cluster,
      taskDefinition: frontendTaskDefinition,
      desiredCount: 1,
      securityGroups: [frontendSecurityGroup],
      vpcSubnets: { subnetType: ec2.SubnetType.PRIVATE_WITH_EGRESS },
      assignPublicIp: false,
      minHealthyPercent: 0,
      maxHealthyPercent: 100,
      circuitBreaker: { rollback: true },
    });

    const loadBalancer = new elbv2.ApplicationLoadBalancer(this, 'LoadBalancer', {
      vpc,
      internetFacing: true,
      securityGroup: albSecurityGroup,
      loadBalancerName: 'ses-demo',
    });
    const listener = loadBalancer.addListener('HttpListener', {
      port: 80,
      open: false,
    });

    listener.addTargets('FrontendTargets', {
      port: 80,
      protocol: elbv2.ApplicationProtocol.HTTP,
      targets: [frontendService],
      healthCheck: {
        path: '/index.html',
        interval: cdk.Duration.seconds(15),
        timeout: cdk.Duration.seconds(5),
        healthyThresholdCount: 2,
        unhealthyThresholdCount: 3,
      },
    });
    listener.addTargets('BackendTargets', {
      port: 8080,
      protocol: elbv2.ApplicationProtocol.HTTP,
      targets: [backendService],
      priority: 10,
      conditions: [elbv2.ListenerCondition.pathPatterns(['/api/*', '/healthz'])],
      healthCheck: {
        path: '/healthz',
        interval: cdk.Duration.seconds(15),
        timeout: cdk.Duration.seconds(5),
        healthyThresholdCount: 2,
        unhealthyThresholdCount: 3,
      },
    });

    backendService.node.addDependency(databaseService);
    backendService.node.addDependency(mqService);

    new cdk.CfnOutput(this, 'LoadBalancerUrl', {
      value: `http://${loadBalancer.loadBalancerDnsName}`,
      description: 'Public URL for the SES demo',
    });
    new cdk.CfnOutput(this, 'EcsClusterName', {
      value: cluster.clusterName,
    });
    new cdk.CfnOutput(this, 'DatabaseServiceName', {
      value: databaseService.serviceName,
    });
    new cdk.CfnOutput(this, 'MqServiceName', {
      value: mqService.serviceName,
    });
    new cdk.CfnOutput(this, 'DatabaseCredentialsSecretArn', {
      value: databaseCredentials.secretArn,
    });
  }
}
