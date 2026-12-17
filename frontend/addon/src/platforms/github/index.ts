import type { PlatformModule } from '../types';
import { githubUi } from './lib';
import { GitHubAppReturn, GitHubAppSetup, GitHubAppStep } from './steps';

export const github: PlatformModule = { ...githubUi, ConnectionStep: GitHubAppStep, AccountSetup: GitHubAppSetup, Return: GitHubAppReturn };
