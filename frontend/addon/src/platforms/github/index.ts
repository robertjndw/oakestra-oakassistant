import type { PlatformModule } from '../types';
import { githubUi } from './lib';
import { GitHubAppReturn, GitHubAppStep } from './steps';

export const github: PlatformModule = { ...githubUi, ConnectionStep: GitHubAppStep, Return: GitHubAppReturn };
